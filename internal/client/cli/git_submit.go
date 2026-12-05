package cli

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	gitapp "dexo/internal/client/app/git"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// NewGitSubmitCommand 选择修改并创建本地提交，再按分支类型执行后续流程。
func NewGitSubmitCommand(logger *slog.Logger) *cobra.Command {
	var config gitapp.LocalFeatureConfig
	var input gitapp.SubmitInput
	command := &cobra.Command{
		Use: "submit", Short: "提交当前修改，功能分支同时集成并推送到 dev",
		Args:    cobra.NoArgs,
		Example: "  dexo git submit\n  dexo git submit -m \"fix: repair login\"",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			if cmd.Flags().Changed("message") && strings.TrimSpace(input.Message) == "" {
				return errors.New("提交说明不能为空")
			}
			workflow, err := newGitWorkflow(cmd, config, logger)
			if err != nil {
				return err
			}
			root, err := gitapp.NewClient(".").RepositoryRoot(cmd.Context())
			if err != nil {
				return err
			}
			client := gitapp.NewClient(root)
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
			conflicts, err := client.ConflictedFiles(cmd.Context())
			if err != nil {
				return err
			}
			if len(conflicts) > 0 {
				conflict := &gitapp.ConflictError{Operation: "commit", Files: conflicts}
				return errors.Join(conflict, printGitConflict(cmd, conflict))
			}
			staged, err := client.HasStagedChanges(cmd.Context())
			if err != nil {
				return err
			}
			if !staged {
				files, err := client.UnstagedFiles(cmd.Context())
				if err != nil {
					return err
				}
				input.Files, err = promptSubmitFiles(cmd, files)
				if err != nil {
					return err
				}
				if hotfix && len(input.Files) == 0 {
					return gitapp.ErrNoStagedChanges
				}
			}
			if (staged || len(input.Files) > 0) && !cmd.Flags().Changed("message") {
				form := huh.NewForm(huh.NewGroup(
					huh.NewInput().Title("提交说明").Placeholder("例如 fix: repair login").
						Validate(func(value string) error {
							if strings.TrimSpace(value) == "" {
								return errors.New("提交说明不能为空")
							}
							return nil
						}).Value(&input.Message),
				)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
				if err := form.RunWithContext(cmd.Context()); err != nil {
					return fmt.Errorf("输入提交说明中断: %w", err)
				}
			}
			title := "正在提交并集成到开发分支…"
			if hotfix {
				title = "正在创建本地修复提交…"
			}
			result, err := withProgress(cmd, title, func() (*gitapp.SubmitResult, error) {
				return workflow.Submit(cmd.Context(), input)
			})
			if err != nil {
				return errors.Join(err, printGitSubmitFailure(cmd, result, err), printGitConflict(cmd, err))
			}
			if hotfix {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ 已在本地修复分支 %q 创建提交 %.7s。\n", result.Branch, result.CommitID)
				return err
			}
			push := result.Pushes[0]
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ 已集成并推送到 %s/%s，当前分支：%s。\n", push.Remote, push.Branch, result.Branch)
			return err
		},
	}
	command.Flags().StringVarP(&input.Message, "message", "m", "", "本地提交说明；创建提交时不传则交互输入")
	command.Flags().String("workflow", "local-feature", "Git 工作流名称，覆盖 dexo.yaml")
	command.Flags().StringVar(&config.Remote, "remote", "origin", "远端名称")
	command.Flags().StringVar(&config.LocalDevBranch, "local-dev", "dev", "本地开发分支名称")
	command.Flags().StringVar(&config.RemoteDevBranch, "remote-dev", "dev", "远端开发分支名称")
	return command
}

func printGitSubmitFailure(cmd *cobra.Command, result *gitapp.SubmitResult, err error) error {
	if result == nil {
		return nil
	}
	stepsErr := printGitFinishFailure(cmd, &gitapp.FinishResult{
		Type: result.Type, Branch: result.Branch, IntegratedInto: result.IntegratedInto,
		Pushes: result.Pushes, CompletedSteps: result.CompletedSteps,
	}, result.Branch)
	var details strings.Builder
	if result.CommitID != "" {
		fmt.Fprintf(&details, "本地提交已保留：%s。\n", result.CommitID)
	}
	if result.StashID != "" {
		var conflict *gitapp.ConflictError
		switch {
		case result.ChangesRestored:
			fmt.Fprintf(&details, "剩余修改已恢复，stash %s 尚未清理。\n", result.StashID)
		case errors.As(err, &conflict) && conflict.Operation == "stash apply":
			fmt.Fprintf(&details, "剩余修改恢复时发生冲突，原始修改仍备份在 stash %s，请处理当前冲突，不要重复应用。\n", result.StashID)
		default:
			fmt.Fprintf(&details, "剩余修改保留在 stash %s。切回 %q 后可执行 git stash apply %s 恢复。\n", result.StashID, result.Branch, result.StashID)
		}
	}
	_, writeErr := fmt.Fprint(cmd.ErrOrStderr(), details.String())
	return errors.Join(stepsErr, writeErr)
}

// promptSubmitFiles 在暂存区为空时选择要提交的文件；返回前不修改暂存区。
func promptSubmitFiles(cmd *cobra.Command, files []string) ([]string, error) {
	if err := cmd.Context().Err(); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	var all bool
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[bool]().Title("暂存区为空，选择提交范围").Description(fmt.Sprintf("发现 %d 个未暂存文件。", len(files))).Options(
			huh.NewOption("全部文件", true),
			huh.NewOption("多选文件", false),
		).Value(&all),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return nil, fmt.Errorf("选择提交范围中断: %w", err)
	}
	if all {
		return files, nil
	}
	options := make([]huh.Option[string], 0, len(files))
	for _, file := range files {
		// 引号转义控制字符，真实路径仍以原值传给 Git。
		options = append(options, huh.NewOption(strconv.Quote(file), file))
	}
	var selected []string
	form = huh.NewForm(huh.NewGroup(
		huh.NewMultiSelect[string]().Title("选择要提交的文件").Options(options...).
			Validate(func(values []string) error {
				if len(values) == 0 {
					return errors.New("请至少选择一个文件")
				}
				return nil
			}).Value(&selected),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return nil, fmt.Errorf("选择提交文件中断: %w", err)
	}
	return selected, nil
}
