package cli

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"dexo/internal/client/app/auth"
	gitapp "dexo/internal/client/app/git"
	"dexo/internal/client/config"
	"dexo/internal/client/database"
	"dexo/internal/client/model"
	"dexo/internal/client/platform"
	"dexo/internal/client/platform/github"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// NewInitCommand 准备仓库，或将已有本地仓库接入 Dexo 工作流。
func NewInitCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "初始化项目或接入已有 Git 仓库",
		Long:  "初始化项目或接入已有 Git 仓库。远端和分支默认使用 origin、main、dev，可在 dexo.yaml 中手动修改。",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			projectDir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("读取当前目录失败: %w", err)
			}
			existing, err := existingInitRepository(cmd, projectDir)
			if err != nil {
				return err
			}
			if existing {
				return finishInitProject(cmd, logger, projectDir)
			}
			if err := checkInitDirectory(projectDir); err != nil {
				return err
			}
			var action string
			form := huh.NewForm(
				huh.NewGroup(huh.NewSelect[string]().Title("选择项目初始化方式").Description("当前目录："+projectDir).Options(
					huh.NewOption("克隆已有仓库", "clone"),
					huh.NewOption("创建新仓库", "create"),
				).Value(&action)),
			).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
			if err := form.RunWithContext(cmd.Context()); err != nil {
				return fmt.Errorf("项目初始化中断: %w", err)
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			switch action {
			case "clone", "create":
			default:
				return fmt.Errorf("不支持的项目初始化方式 %q", action)
			}
			db, err := database.Init()
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, database.Close(db)) }()
			storage := auth.NewStorage(db)
			manager := auth.NewManager(storage, logger)
			credentials, err := manager.List(cmd.Context())
			if err != nil {
				return err
			}
			credential, err := promptInitCredential(cmd, credentials)
			if err != nil {
				return err
			}
			logger.DebugContext(cmd.Context(), "选择项目初始化方式", "project_dir", projectDir,
				"action", action, "credential", credential.Name, "platform", credential.Platform)
			var repository *platform.Repository
			switch action {
			case "clone":
				repository, err = cloneInitRepository(cmd, storage, credential, projectDir)
			case "create":
				repository, err = createInitRepository(cmd, storage, credential, projectDir)
			}
			if err != nil {
				var cloneErr *gitapp.CloneError
				if errors.As(err, &cloneErr) {
					logger.ErrorContext(cmd.Context(), "仓库克隆失败", "project_dir", projectDir,
						"error", cloneErr.Err, "git_stderr", cloneErr.Stderr)
				}
				return err
			}
			logger.InfoContext(cmd.Context(), "仓库克隆完成", "project_dir", projectDir,
				"credential", credential.Name, "repository", repository.FullName)
			if action == "create" {
				return finishNewInitProject(cmd, logger, manager, credential.Name, projectDir)
			}
			return finishClonedInitProject(cmd, logger, manager, credential.Name, projectDir)
		},
	}
}

func finishClonedInitProject(cmd *cobra.Command, logger *slog.Logger, manager *auth.Manager, credentialName, projectDir string) error {
	canonicalDir, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return err
	}
	if err := manager.Use(cmd.Context(), auth.UseDTO{ProjectDir: canonicalDir, CredentialName: credentialName}); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(projectDir, config.FileName)); errors.Is(err, os.ErrNotExist) {
		if err := initProjectConfig(cmd, projectDir); err != nil {
			return fmt.Errorf("项目配置初始化未完成: %w", err)
		}
		logger.InfoContext(cmd.Context(), "克隆项目配置已生成，等待手动对齐", "project_dir", projectDir)
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "请按存量项目接入文档，手动对齐 dexo.yaml 中的远端、主干和开发分支，以及本地分支的上游关系，再使用工作流命令。")
		return err
	} else if err != nil {
		return fmt.Errorf("检查项目配置失败: %w", err)
	}
	cfg, err := config.Load(projectDir)
	if err != nil {
		return err
	}
	if err := gitapp.PrepareDevelopmentBranch(cmd.Context(), projectDir, cfg.Git.Remote, cfg.Git.Branches.Dev); err != nil {
		return err
	}
	logger.InfoContext(cmd.Context(), "克隆项目初始化完成", "project_dir", projectDir, "dev_branch", cfg.Git.Branches.Dev)
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "项目初始化完成，当前分支：%s\n", cfg.Git.Branches.Dev)
	return err
}

func finishNewInitProject(cmd *cobra.Command, logger *slog.Logger, manager *auth.Manager, credentialName, projectDir string) error {
	canonicalDir, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return err
	}
	if err := manager.Use(cmd.Context(), auth.UseDTO{ProjectDir: canonicalDir, CredentialName: credentialName}); err != nil {
		return err
	}
	if err := initProjectConfig(cmd, projectDir); err != nil {
		return fmt.Errorf("项目配置初始化未完成: %w", err)
	}
	cfg, err := config.Load(projectDir)
	if err != nil {
		return err
	}
	result, err := withProgress(cmd, fmt.Sprintf("正在提交配置并推送 %s 和 %s…", cfg.Git.Branches.Main, cfg.Git.Branches.Dev), func() (*gitapp.InitializeResult, error) {
		return gitapp.InitializeRepository(cmd.Context(), projectDir, gitapp.InitializeInput{
			ConfigFile: config.FileName, Remote: cfg.Git.Remote,
			MainBranch: cfg.Git.Branches.Main, DevBranch: cfg.Git.Branches.Dev,
		})
	})
	if err != nil {
		var stepsErr error
		if result != nil {
			stepsErr = printGitCompletedSteps(cmd, result.CompletedSteps)
		}
		_, writeErr := fmt.Fprintln(cmd.ErrOrStderr(), "远端仓库和本地执行结果已保留，请根据已完成步骤处理；重新执行 init 不会自动重做首次提交或推送。")
		return errors.Join(err, stepsErr, writeErr)
	}
	logger.InfoContext(cmd.Context(), "新仓库初始化完成", "project_dir", projectDir,
		"main_branch", cfg.Git.Branches.Main, "dev_branch", cfg.Git.Branches.Dev)
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ 已推送 %s 和 %s\n\n项目初始化完成，当前分支：%s\n", cfg.Git.Branches.Main, cfg.Git.Branches.Dev, cfg.Git.Branches.Dev)
	return err
}

func existingInitRepository(cmd *cobra.Command, projectDir string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(projectDir, ".git")); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("检查当前 Git 仓库失败: %w", err)
	}
	_, err := gitapp.NewClient(projectDir).RepositoryRoot(cmd.Context())
	if cmd.Context().Err() != nil {
		return false, cmd.Context().Err()
	}
	if err != nil {
		return false, fmt.Errorf("当前 Git 仓库不可用，请检查后重试: %w", err)
	}
	return true, nil
}

func finishInitProject(cmd *cobra.Command, logger *slog.Logger, projectDir string) error {
	if err := initProjectConfig(cmd, projectDir); err != nil {
		return fmt.Errorf("项目配置初始化未完成: %w", err)
	}
	logger.InfoContext(cmd.Context(), "项目初始化完成", "project_dir", projectDir,
		"config_file", filepath.Join(projectDir, config.FileName))
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "项目初始化完成。")
	return err
}

func initProjectConfig(cmd *cobra.Command, projectDir string) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	path := filepath.Join(projectDir, config.FileName)
	if _, err := os.Stat(path); err == nil {
		if _, err := config.Load(projectDir); err != nil {
			return fmt.Errorf("已有项目配置无效，原文件已保留，请检查 %q: %w", path, err)
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "✓ 已复用项目配置 dexo.yaml")
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查项目配置失败: %w", err)
	}
	cfg, err := promptInitGitConfig(cmd)
	if err != nil {
		return err
	}
	if err := config.Create(projectDir, cfg); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "✓ 已生成项目配置 dexo.yaml")
	return err
}

func promptInitGitConfig(cmd *cobra.Command) (config.Config, error) {
	cfg := config.Default()
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择 Git 工作流").Options(
			huh.NewOption("本地功能分支工作流（local-feature）", "local-feature"),
		).Value(&cfg.Git.Workflow),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return cfg, fmt.Errorf("选择 Git 工作流中断: %w", err)
	}
	return cfg, cmd.Context().Err()
}

func checkInitDirectory(projectDir string) error {
	entries, err := os.ReadDir(projectDir)
	if err != nil {
		return fmt.Errorf("读取当前目录失败: %w", err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("当前目录 %q 不为空，文件、隐藏文件和子目录均计入检查，请在空目录中执行 dexo init", projectDir)
	}
	return nil
}

func createInitRepository(cmd *cobra.Command, storage *auth.Storage, credential *model.Credential, projectDir string) (*platform.Repository, error) {
	if credential.Platform != model.PlatformGitHub {
		return nil, errors.New("创建新仓库暂仅支持 GitHub 凭据，GitLab 仓库创建尚未接入")
	}
	stored, err := storage.GetByName(cmd.Context(), credential.Name)
	if err != nil {
		return nil, err
	}
	return createAndCloneInitRepository(cmd, &github.Client{}, stored, projectDir)
}

func createAndCloneInitRepository(cmd *cobra.Command, client platform.Platform, credential *model.Credential, projectDir string) (*platform.Repository, error) {
	input, err := promptInitRepositoryInfo(cmd, client, credential.Token, projectDir)
	if err != nil {
		return nil, err
	}
	namespace := input.Namespace
	if namespace == "" {
		namespace, err = withProgress(cmd, "正在获取 GitHub 账号…", func() (string, error) {
			return client.VerifyToken(cmd.Context(), credential.Token)
		})
		if err != nil {
			return nil, fmt.Errorf("获取当前 GitHub 账号失败: %w", err)
		}
	}
	_, err = withProgress(cmd, "正在检查远端仓库…", func() (*platform.Repository, error) {
		return client.GetRepository(cmd.Context(), credential.Token, platform.GetRepositoryInput{Namespace: namespace, Name: input.Name})
	})
	if err == nil {
		return nil, fmt.Errorf("仓库 %q 已存在，请选择“克隆已有仓库”", namespace+"/"+input.Name)
	}
	if !errors.Is(err, platform.ErrRepositoryNotFound) {
		return nil, fmt.Errorf("检查远端仓库失败: %w", err)
	}
	if err := cmd.Context().Err(); err != nil {
		return nil, err
	}
	if err := checkInitDirectory(projectDir); err != nil {
		return nil, err
	}
	if err := gitapp.NewClient(projectDir).CheckIdentity(cmd.Context()); err != nil {
		return nil, err
	}
	// 查询 404 也可能表示无权访问，是否允许创建最终由创建 API 判断。
	repository, err := withProgress(cmd, "正在创建远端仓库…", func() (*platform.Repository, error) {
		return client.CreateRepository(cmd.Context(), credential.Token, input)
	})
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "✓ 已创建仓库 %s\n", repository.FullName); err != nil {
		return nil, fmt.Errorf("远端仓库 %q 已创建，但输出结果失败: %w", repository.FullName, err)
	}
	if err := cloneGitHubRepository(cmd, repository, credential.Token, projectDir); err != nil {
		_, writeErr := fmt.Fprintf(cmd.ErrOrStderr(), "远端仓库 %q 已保留，请检查当前目录后，通过“克隆已有仓库”继续。\n", repository.FullName)
		return nil, errors.Join(err, writeErr)
	}
	return repository, nil
}

func promptInitRepositoryInfo(cmd *cobra.Command, client platform.Platform, token, projectDir string) (platform.CreateRepositoryInput, error) {
	input := platform.CreateRepositoryInput{Name: filepath.Base(projectDir), Private: true}
	if err := cmd.Context().Err(); err != nil {
		return input, err
	}
	var organization bool
	typeForm := huh.NewForm(huh.NewGroup(
		huh.NewSelect[bool]().Title("选择仓库类型").Options(
			huh.NewOption("个人仓库", false),
			huh.NewOption("组织仓库", true),
		).Value(&organization),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := typeForm.RunWithContext(cmd.Context()); err != nil {
		return input, fmt.Errorf("选择仓库类型中断: %w", err)
	}
	if err := cmd.Context().Err(); err != nil {
		return input, err
	}
	validName := func(value string) error {
		value = strings.TrimSpace(value)
		if value == "" || value == "." || value == ".." || strings.ContainsAny(value, "/\\\r\n\x00") {
			return errors.New("名称不能为空或包含无效路径字符")
		}
		return nil
	}
	if organization {
		namespace, err := promptInitOrganization(cmd, client, token)
		if err != nil {
			return input, err
		}
		input.Namespace = namespace
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewInput().Title("仓库名称").Validate(validName).Value(&input.Name)),
		huh.NewGroup(huh.NewInput().Title("仓库描述（可选）").Value(&input.Description)),
		huh.NewGroup(huh.NewSelect[bool]().Title("仓库可见性").Options(
			huh.NewOption("私有", true), huh.NewOption("公开", false),
		).Value(&input.Private)),
	).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return input, fmt.Errorf("填写仓库信息中断: %w", err)
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Namespace = strings.TrimSpace(input.Namespace)
	return input, cmd.Context().Err()
}

func promptInitOrganization(cmd *cobra.Command, client platform.Platform, token string) (string, error) {
	const (
		nextPage     = -1
		previousPage = -2
	)
	for page := 1; ; {
		if err := cmd.Context().Err(); err != nil {
			return "", err
		}
		result, err := withProgress(cmd, "正在查询组织列表…", func() (*platform.ListOrganizationsResult, error) {
			return client.ListOrganizations(cmd.Context(), token, platform.ListOrganizationsInput{Page: page, PerPage: 30})
		})
		if err != nil {
			return "", fmt.Errorf("查询组织列表失败: %w", err)
		}
		if page == 1 && len(result.Organizations) == 0 && !result.HasNext {
			return "", errors.New("未获取到可选组织，请确认组织成员关系及 Token 权限；GitHub 细粒度 Token 在此接口会返回空列表，可改用具备 user 或 read:org 权限的经典 Token")
		}
		options := make([]huh.Option[int], 0, len(result.Organizations)+2)
		for i, organization := range result.Organizations {
			options = append(options, huh.NewOption(organization.Name, i))
		}
		if page > 1 {
			options = append(options, huh.NewOption("上一页", previousPage))
		}
		if result.HasNext {
			options = append(options, huh.NewOption("下一页", nextPage))
		}
		selected := options[0].Value
		form := huh.NewForm(huh.NewGroup(
			huh.NewSelect[int]().Title("选择所属组织").Description(fmt.Sprintf("第 %d 页，创建仓库的权限由 GitHub 校验。", page)).
				Options(options...).Value(&selected),
		)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
		if err := form.RunWithContext(cmd.Context()); err != nil {
			return "", fmt.Errorf("选择组织中断: %w", err)
		}
		if err := cmd.Context().Err(); err != nil {
			return "", err
		}
		switch selected {
		case nextPage:
			page++
		case previousPage:
			page--
		default:
			return result.Organizations[selected].Name, nil
		}
	}
}

func cloneInitRepository(cmd *cobra.Command, storage *auth.Storage, credential *model.Credential, projectDir string) (*platform.Repository, error) {
	if credential.Platform != model.PlatformGitHub {
		return nil, errors.New("克隆已有仓库暂仅支持 GitHub 凭据，GitLab 仓库选择尚未接入")
	}
	stored, err := storage.GetByName(cmd.Context(), credential.Name)
	if err != nil {
		return nil, err
	}
	repository, err := promptInitRepository(cmd, &github.Client{}, stored.Token)
	if err != nil {
		return nil, err
	}
	if err := cloneGitHubRepository(cmd, repository, stored.Token, projectDir); err != nil {
		return nil, err
	}
	return repository, nil
}

func cloneGitHubRepository(cmd *cobra.Command, repository *platform.Repository, token, projectDir string) error {
	cloneURL, err := url.Parse(repository.CloneURL)
	if err != nil || cloneURL.Scheme != "https" || cloneURL.Host != "github.com" {
		return errors.New("GitHub 返回的克隆地址无效")
	}
	_, err = withProgress(cmd, "正在克隆仓库 "+repository.FullName+"…", func() (struct{}, error) {
		return struct{}{}, gitapp.NewClient(projectDir).Clone(cmd.Context(), gitapp.CloneInput{
			URL: repository.CloneURL, Username: "x-access-token", Token: token,
		})
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "✓ 已克隆到当前目录")
	return err
}

// promptInitRepository 按页查询并选择仓库，不执行克隆。
func promptInitRepository(cmd *cobra.Command, client platform.Platform, token string) (*platform.Repository, error) {
	const (
		nextPage     = -1
		previousPage = -2
	)
	for page := 1; ; {
		if err := cmd.Context().Err(); err != nil {
			return nil, err
		}
		result, err := withProgress(cmd, "正在查询仓库列表…", func() (*platform.ListRepositoriesResult, error) {
			return client.ListRepositories(cmd.Context(), token, platform.ListRepositoriesInput{Page: page, PerPage: 30})
		})
		if err != nil {
			return nil, fmt.Errorf("查询仓库列表失败: %w", err)
		}
		if page == 1 && len(result.Repositories) == 0 && !result.HasNext {
			return nil, errors.New("当前凭据下没有可选择的仓库，请检查仓库是否存在以及 Token 的仓库访问权限")
		}
		options := make([]huh.Option[int], 0, len(result.Repositories)+2)
		for i, repository := range result.Repositories {
			options = append(options, huh.NewOption(repository.FullName, i))
		}
		if page > 1 {
			options = append(options, huh.NewOption("上一页", previousPage))
		}
		if result.HasNext {
			options = append(options, huh.NewOption("下一页", nextPage))
		}
		selected := options[0].Value
		form := huh.NewForm(huh.NewGroup(
			huh.NewSelect[int]().Title("选择要克隆的仓库").Description(fmt.Sprintf("第 %d 页", page)).
				Options(options...).Value(&selected),
		)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
		if err := form.RunWithContext(cmd.Context()); err != nil {
			return nil, fmt.Errorf("选择仓库中断: %w", err)
		}
		if err := cmd.Context().Err(); err != nil {
			return nil, err
		}
		switch selected {
		case nextPage:
			page++
		case previousPage:
			page--
		default:
			return &result.Repositories[selected], nil
		}
	}
}

// promptInitCredential 只选择本地凭据，不读取或验证 Token。
func promptInitCredential(cmd *cobra.Command, credentials []model.Credential) (*model.Credential, error) {
	if err := cmd.Context().Err(); err != nil {
		return nil, err
	}
	if len(credentials) == 0 {
		return nil, errors.New("暂无凭据，请先执行 dexo auth add 添加")
	}
	options := make([]huh.Option[string], 0, len(credentials))
	for _, credential := range credentials {
		label := fmt.Sprintf("%s（%s / %s）", credential.Name, credential.Platform, credential.Username)
		options = append(options, huh.NewOption(label, credential.Name))
	}
	var name string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择项目凭据").Options(options...).Value(&name),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return nil, fmt.Errorf("选择项目凭据中断: %w", err)
	}
	if err := cmd.Context().Err(); err != nil {
		return nil, err
	}
	for i := range credentials {
		if credentials[i].Name == name {
			return &credentials[i], nil
		}
	}
	return nil, errors.New("未选择有效的项目凭据")
}
