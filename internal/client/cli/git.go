package cli

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	gitapp "dexo/internal/client/app/git"
	projectconfig "dexo/internal/client/config"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// NewGitCommand 创建 Git 命令分组，支持 feature 和 hotfix 的开发操作。
func NewGitCommand(logger *slog.Logger) *cobra.Command {
	command := &cobra.Command{
		Use:   "git",
		Short: "执行团队 Git 工作流",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGit(cmd)
		},
	}
	command.AddCommand(
		NewGitStartCommand(logger),
		NewGitSyncCommand(logger),
		NewGitSubmitCommand(logger),
		NewGitFinishCommand(logger),
		NewGitPromoteCommand(logger),
	)
	return command
}

func runGit(cmd *cobra.Command) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	var action string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择 Git 操作").Options(
			huh.NewOption("开始（start）", "start"),
			huh.NewOption("同步功能分支（sync）", "sync"),
			huh.NewOption("提交（submit）", "submit"),
			huh.NewOption("完成（finish）", "finish"),
			huh.NewOption("提升到主干（promote）", "promote"),
		).Value(&action),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("选择 Git 操作中断: %w", err)
	}
	selected, _, err := cmd.Find([]string{action})
	if err != nil {
		return err
	}
	if selected == cmd || selected.RunE == nil {
		return errors.New("未选择有效的 Git 操作")
	}
	selected.SetContext(cmd.Context())
	return selected.RunE(selected, nil)
}

// NewGitStartCommand 选择任务类型，创建并切换本地功能分支或修复分支。
func NewGitStartCommand(logger *slog.Logger) *cobra.Command {
	var config gitapp.LocalFeatureConfig
	var taskType string
	command := &cobra.Command{
		Use:   "start [name]",
		Short: "开始功能开发或线上修复",
		Example: "  dexo git start\n" +
			"  dexo git start login --type feature\n" +
			"  dexo git start login-error --type hotfix",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			input := gitapp.StartInput{Type: gitapp.TaskType(taskType)}
			if !cmd.Flags().Changed("type") {
				form := huh.NewForm(huh.NewGroup(
					huh.NewSelect[gitapp.TaskType]().Title("选择分支类型").Options(
						huh.NewOption("功能分支（基于开发分支）", gitapp.TaskTypeFeature),
						huh.NewOption("修复分支（基于最新 Tag）", gitapp.TaskTypeHotfix),
					).Value(&input.Type),
				)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
				if err := form.RunWithContext(cmd.Context()); err != nil {
					return fmt.Errorf("选择分支类型中断: %w", err)
				}
			}
			if input.Type != gitapp.TaskTypeFeature && input.Type != gitapp.TaskTypeHotfix {
				return fmt.Errorf("不支持的分支类型 %q，请使用 feature 或 hotfix", input.Type)
			}
			label := "功能"
			if input.Type == gitapp.TaskTypeHotfix {
				label = "修复"
			}
			var name string
			if len(args) > 0 {
				name = args[0]
			} else {
				form := huh.NewForm(huh.NewGroup(
					huh.NewInput().Title(label + "名称").Placeholder("例如 login").
						Validate(func(value string) error {
							if strings.TrimSpace(value) == "" {
								return fmt.Errorf("%s名称不能为空", label)
							}
							return nil
						}).Value(&name),
				)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
				if err := form.RunWithContext(cmd.Context()); err != nil {
					return fmt.Errorf("输入%s名称中断: %w", label, err)
				}
			}
			input.Name = name
			workflow, err := newGitWorkflow(cmd, config, logger)
			if err != nil {
				return err
			}
			result, err := workflow.Start(cmd.Context(), input)
			if err != nil {
				if result != nil {
					return errors.Join(err, printGitCompletedSteps(cmd, result.CompletedSteps))
				}
				return err
			}
			base := result.BaseBranch
			if result.Type == gitapp.TaskTypeHotfix {
				base = "Tag " + result.BaseTag
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "已创建并切换到%s分支 %q（基于 %s）。\n", label, result.Branch, base)
			return err
		},
	}
	command.Flags().StringVar(&taskType, "type", "", "分支类型：feature 或 hotfix；不传则交互选择")
	command.Flags().String("workflow", "local-feature", "Git 工作流名称，覆盖 dexo.yaml")
	command.Flags().StringVar(&config.Remote, "remote", "origin", "远端名称")
	command.Flags().StringVar(&config.LocalDevBranch, "local-dev", "dev", "本地开发分支名称")
	command.Flags().StringVar(&config.RemoteDevBranch, "remote-dev", "dev", "远端开发分支名称")
	return command
}

// NewGitSyncCommand 同步开发分支，并 rebase 当前本地功能分支。
func NewGitSyncCommand(logger *slog.Logger) *cobra.Command {
	var config gitapp.LocalFeatureConfig
	command := &cobra.Command{
		Use:   "sync",
		Short: "同步当前功能分支与团队开发进度",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			workflow, err := newGitWorkflow(cmd, config, logger)
			if err != nil {
				return err
			}
			result, err := workflow.Sync(cmd.Context())
			if err != nil {
				if result != nil {
					err = errors.Join(err, printGitCompletedSteps(cmd, result.CompletedSteps))
				}
				return errors.Join(err, printGitConflict(cmd, err))
			}
			if !result.Changed {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "功能分支 %q 已是最新状态（基于 %s），无需更新。\n", result.Branch, result.BaseBranch)
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "功能分支 %q 已同步到开发分支 %q。\n", result.Branch, result.BaseBranch)
			return err
		},
	}
	command.Flags().String("workflow", "local-feature", "Git 工作流名称，覆盖 dexo.yaml")
	command.Flags().StringVar(&config.Remote, "remote", "origin", "远端名称")
	command.Flags().StringVar(&config.LocalDevBranch, "local-dev", "dev", "本地开发分支名称")
	command.Flags().StringVar(&config.RemoteDevBranch, "remote-dev", "dev", "远端开发分支名称")
	return command
}

// NewGitFinishCommand 根据当前分支完成功能开发或同步修复，hotfix 始终保留分支。
func NewGitFinishCommand(logger *slog.Logger) *cobra.Command {
	var config gitapp.LocalFeatureConfig
	var input gitapp.FinishInput
	command := &cobra.Command{
		Use:   "finish",
		Short: "根据当前分支完成功能开发或同步修复",
		Example: "  dexo git finish\n" +
			"  dexo git finish --delete-branch=false\n" +
			"  dexo git finish --base-tag v1.0.0",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			client := gitapp.NewClient(".")
			busy, err := client.OperationInProgress(cmd.Context())
			if err != nil {
				return err
			}
			if busy {
				return gitapp.ErrOperationInProgress
			}
			branch, err := client.CurrentBranch(cmd.Context())
			if err != nil {
				return err
			}
			hotfix := strings.HasPrefix(branch, "hotfix/")
			if !hotfix && !strings.HasPrefix(branch, "feat/") {
				return fmt.Errorf("当前分支 %q 不是功能或修复分支: %w", branch, gitapp.ErrUnsupportedTaskType)
			}
			if hotfix && !cmd.Flags().Changed("base-tag") {
				form := huh.NewForm(huh.NewGroup(
					huh.NewInput().Title("修复起点 Tag").Placeholder("例如 v1.0.0").
						Description("填写创建修复分支时使用的原始 Tag，不是修复后新建的 Tag。").
						Validate(func(value string) error {
							if strings.TrimSpace(value) == "" {
								return errors.New("修复起点 Tag 不能为空")
							}
							return nil
						}).Value(&input.BaseTag),
				)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
				if err := form.RunWithContext(cmd.Context()); err != nil {
					return fmt.Errorf("输入修复起点 Tag 中断: %w", err)
				}
			}
			if !hotfix && !cmd.Flags().Changed("delete-branch") {
				form := huh.NewForm(huh.NewGroup(
					huh.NewConfirm().Title("完成后是否删除当前本地功能分支？").
						Description("仅在同步、合入和推送全部成功后删除。").
						Affirmative("删除").Negative("保留").Value(&input.DeleteBranch),
				)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
				if err := form.RunWithContext(cmd.Context()); err != nil {
					return fmt.Errorf("选择分支清理方式中断: %w", err)
				}
			}
			workflow, err := newGitWorkflow(cmd, config, logger)
			if err != nil {
				return err
			}
			result, err := workflow.Finish(cmd.Context(), input)
			if err != nil {
				err = errors.Join(err, printGitFinishFailure(cmd, result, branch))
				return errors.Join(err, printGitConflict(cmd, err))
			}
			if result.Type == gitapp.TaskTypeHotfix {
				pushes := make([]string, 0, len(result.Pushes))
				for _, push := range result.Pushes {
					pushes = append(pushes, push.Remote+"/"+push.Branch)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "修复分支 %q 同步完成。\n修复提交已同步到本地分支：%s。\n已推送：%s。\n本地和远端修复分支均已保留。\n",
					result.Branch, strings.Join(result.IntegratedInto, "、"), strings.Join(pushes, "、"))
				return err
			}
			state := "保留"
			if result.BranchDeleted {
				state = "删除"
			}
			push := result.Pushes[0]
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "功能分支 %q 已合入 %q，并推送到 %s/%s。\n本地功能分支已%s。\n",
				result.Branch, result.IntegratedInto[0], push.Remote, push.Branch, state)
			return err
		},
	}
	command.Flags().String("workflow", "local-feature", "Git 工作流名称，覆盖 dexo.yaml")
	command.Flags().StringVar(&config.Remote, "remote", "origin", "远端名称")
	command.Flags().StringVar(&config.LocalDevBranch, "local-dev", "dev", "本地开发分支名称")
	command.Flags().StringVar(&config.RemoteDevBranch, "remote-dev", "dev", "远端开发分支名称")
	command.Flags().StringVar(&config.LocalMainBranch, "local-main", "main", "本地主干分支名称（hotfix）")
	command.Flags().StringVar(&config.RemoteMainBranch, "remote-main", "main", "远端主干分支名称（hotfix）")
	command.Flags().StringVar(&input.BaseTag, "base-tag", "", "修复分支创建时的原始 Tag；hotfix 不传则交互输入")
	command.Flags().BoolVar(&input.DeleteBranch, "delete-branch", false, "仅 feature：成功后删除本地功能分支；--delete-branch=false 保留，不传则交互选择")
	return command
}

// newGitWorkflow 从项目根目录读取配置，仅使用显式命令行参数覆盖，并绑定项目日志字段。
func newGitWorkflow(cmd *cobra.Command, overrides gitapp.LocalFeatureConfig, logger *slog.Logger) (gitapp.Workflow, error) {
	projectDir, err := gitapp.NewClient(".").RepositoryRoot(cmd.Context())
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	cfg, err := projectconfig.Load(projectDir)
	if err != nil {
		return nil, err
	}
	workflowName := cfg.Git.Workflow
	if cmd.Flags().Changed("workflow") {
		workflowName, err = cmd.Flags().GetString("workflow")
		if err != nil {
			return nil, err
		}
	}
	if workflowName != "local-feature" {
		return nil, fmt.Errorf("不支持的 Git 工作流 %q，目前仅支持 local-feature", workflowName)
	}
	config := gitapp.LocalFeatureConfig{
		Remote:           cfg.Git.Remote,
		LocalMainBranch:  cfg.Git.Branches.Main,
		RemoteMainBranch: cfg.Git.Branches.Main,
		LocalDevBranch:   cfg.Git.Branches.Dev,
		RemoteDevBranch:  cfg.Git.Branches.Dev,
	}
	fields := []struct {
		flag   string
		value  string
		target *string
	}{
		{"remote", overrides.Remote, &config.Remote},
		{"local-main", overrides.LocalMainBranch, &config.LocalMainBranch},
		{"remote-main", overrides.RemoteMainBranch, &config.RemoteMainBranch},
		{"local-dev", overrides.LocalDevBranch, &config.LocalDevBranch},
		{"remote-dev", overrides.RemoteDevBranch, &config.RemoteDevBranch},
	}
	for _, field := range fields {
		if !cmd.Flags().Changed(field.flag) {
			continue
		}
		if strings.TrimSpace(field.value) == "" {
			return nil, fmt.Errorf("--%s 不能为空", field.flag)
		}
		*field.target = field.value
	}
	return gitapp.NewLocalFeatureWorkflow(gitapp.NewClient(projectDir), config, logger.With("project_dir", projectDir)), nil
}

func printGitFinishFailure(cmd *cobra.Command, result *gitapp.FinishResult, branch string) error {
	if result == nil {
		return nil
	}
	stepsErr := printGitCompletedSteps(cmd, result.CompletedSteps)
	hotfix := strings.HasPrefix(branch, "hotfix/")
	integratedFormat := "已合入本地开发分支：%s。\n"
	retryHint := "本地集成结果已保留。请先处理推送失败原因，再切回该功能分支重试。"
	if hotfix {
		integratedFormat = "修复提交已同步到本地分支：%s。\n"
		retryHint = "请先处理推送失败原因，再切回该修复分支重试。"
	}

	var details strings.Builder
	if len(result.IntegratedInto) > 0 {
		fmt.Fprintf(&details, integratedFormat, strings.Join(result.IntegratedInto, "、"))
	}
	for _, push := range result.Pushes {
		state := "未完成"
		if push.Pushed {
			state = "已完成"
		}
		fmt.Fprintf(&details, "推送 %s/%s：%s。\n", push.Remote, push.Branch, state)
		if !push.Pushed {
			fmt.Fprintln(&details, retryHint)
			continue
		}
		if hotfix && push.Branch == branch {
			fmt.Fprintf(&details, "远端修复分支 %s/%s 已保留。\n", push.Remote, push.Branch)
		}
	}
	if result.Type == gitapp.TaskTypeFeature && !result.BranchDeleted {
		fmt.Fprintf(&details, "本地功能分支 %q 已保留。\n", result.Branch)
	}
	if hotfix {
		fmt.Fprintf(&details, "本地修复分支 %q 已保留。\n", branch)
	}
	_, writeErr := fmt.Fprint(cmd.ErrOrStderr(), details.String())
	return errors.Join(stepsErr, writeErr)
}

func printGitConflict(cmd *cobra.Command, err error) error {
	var conflict *gitapp.ConflictError
	if !errors.As(err, &conflict) {
		return nil
	}
	if conflict.Operation == "commit" || conflict.Operation == "stash apply" {
		_, writeErr := fmt.Fprintf(cmd.ErrOrStderr(), "冲突文件：\n  %s\n冲突现场已保留，请在编辑器中解决冲突，并使用 git add 标记已解决。\n", strings.Join(conflict.Files, "\n  "))
		return writeErr
	}
	_, writeErr := fmt.Fprintf(cmd.ErrOrStderr(),
		"冲突文件：\n  %s\n%s 已暂停，冲突现场已保留。\n请解决冲突并暂存文件，然后执行 git %s --continue；或执行 git %s --abort 放弃本次 %s。\n",
		strings.Join(conflict.Files, "\n  "), conflict.Operation, conflict.Operation, conflict.Operation, conflict.Operation)
	return writeErr
}

func printGitCompletedSteps(cmd *cobra.Command, steps []string) error {
	if len(steps) == 0 {
		return nil
	}
	labels := map[string]string{
		"check_repository":          "仓库检查",
		"check_worktree":            "工作区检查",
		"fetch":                     "获取远端开发分支",
		"sync_base_branch":          "同步本地开发分支",
		"create_branch":             "创建本地分支",
		"read_latest_tag":           "查询远端最新 Tag",
		"fetch_tag":                 "获取远端 Tag",
		"fetch_base_tag":            "获取修复起点 Tag",
		"check_hotfix_commits":      "检查修复提交范围",
		"push_hotfix_branch":        "推送修复分支",
		"switch_feature_branch":     "切回功能分支",
		"rebase":                    "整理功能提交",
		"merge_feature_branch":      "合入开发分支",
		"promote_dev_to_main":       "将开发分支合入主干",
		"push":                      "推送开发分支",
		"delete_feature_branch":     "删除本地功能分支",
		"commit_config":             "提交项目配置",
		"push_initial_main":         "推送主干分支并设置上游",
		"create_initial_dev":        "创建并切换开发分支",
		"push_initial_dev":          "推送开发分支并设置上游",
		"stage_files":               "暂存所选文件",
		"check_staged_changes":      "检查暂存区",
		"commit_feature":            "创建本地功能提交",
		"commit_hotfix":             "创建本地修复提交",
		"stash_remaining_changes":   "保留剩余修改到 stash",
		"return_feature_branch":     "返回功能分支",
		"return_hotfix_branch":      "返回修复分支",
		"restore_remaining_changes": "恢复剩余修改",
	}
	completed := make([]string, 0, len(steps))
	for _, step := range steps {
		label, ok := labels[step]
		if !ok {
			switch {
			case strings.HasPrefix(step, "fetch_"):
				label = "获取 " + strings.TrimPrefix(step, "fetch_") + " 对应远端分支"
			case strings.HasPrefix(step, "sync_"):
				label = "同步本地分支 " + strings.TrimPrefix(step, "sync_")
			case strings.HasPrefix(step, "cherry_pick_"):
				label = "同步修复到 " + strings.TrimPrefix(step, "cherry_pick_")
			case strings.HasPrefix(step, "push_"):
				label = "推送 " + strings.TrimPrefix(step, "push_") + " 对应远端分支"
			default:
				label = step
			}
		}
		completed = append(completed, label)
	}
	_, err := fmt.Fprintf(cmd.ErrOrStderr(), "已完成：%s。\n", strings.Join(completed, " → "))
	return err
}
