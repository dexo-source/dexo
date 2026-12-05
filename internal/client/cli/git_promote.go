package cli

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	gitapp "dexo/internal/client/app/git"

	"github.com/spf13/cobra"
)

// NewGitPromoteCommand 将开发分支整体合入主干并推送。
func NewGitPromoteCommand(logger *slog.Logger) *cobra.Command {
	var config gitapp.LocalFeatureConfig
	command := &cobra.Command{
		Use: "promote", Short: "将开发分支合入主干并推送",
		Long: "将开发分支中的全部已有提交合入主干并推送，成功后停留在主干。\n" +
			"支持快进和普通合并；冲突时保留 Git merge 现场，处理后可重新执行本命令。",
		Args: cobra.NoArgs,
		Example: "  dexo git promote\n" +
			"  dexo git promote --remote origin --local-main main --remote-main main --local-dev dev --remote-dev dev",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			workflow, err := newGitWorkflow(cmd, config, logger)
			if err != nil {
				return err
			}
			result, err := withProgress(cmd, "正在将开发分支合入主干并推送…", func() (*gitapp.PromoteResult, error) {
				return workflow.Promote(cmd.Context())
			})
			if err != nil {
				return errors.Join(err, printGitPromoteFailure(cmd, result), printGitConflict(cmd, err))
			}
			push := result.Pushes[0]
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ 已将 %q 合入 %q，并推送到 %s/%s。\n当前分支：%s\n",
				result.SourceBranch, result.TargetBranch, push.Remote, push.Branch, result.TargetBranch)
			return err
		},
	}
	command.Flags().String("workflow", "local-feature", "Git 工作流名称，覆盖 dexo.yaml")
	command.Flags().StringVar(&config.Remote, "remote", "origin", "远端名称")
	command.Flags().StringVar(&config.LocalMainBranch, "local-main", "main", "本地主干分支名称")
	command.Flags().StringVar(&config.RemoteMainBranch, "remote-main", "main", "远端主干分支名称")
	command.Flags().StringVar(&config.LocalDevBranch, "local-dev", "dev", "本地开发分支名称")
	command.Flags().StringVar(&config.RemoteDevBranch, "remote-dev", "dev", "远端开发分支名称")
	return command
}

func printGitPromoteFailure(cmd *cobra.Command, result *gitapp.PromoteResult) error {
	if result == nil {
		return nil
	}
	stepsErr := printGitCompletedSteps(cmd, result.CompletedSteps)
	var details strings.Builder
	if result.Integrated {
		fmt.Fprintf(&details, "本地主干 %q 已包含开发分支 %q 的提交。\n", result.TargetBranch, result.SourceBranch)
	}
	for _, push := range result.Pushes {
		state := "未完成"
		if push.Pushed {
			state = "已完成"
		}
		fmt.Fprintf(&details, "推送 %s/%s：%s。\n", push.Remote, push.Branch, state)
		if !push.Pushed {
			fmt.Fprintln(&details, "本地合并结果已保留。请先处理推送失败原因，再执行 dexo git promote 重试。")
		}
	}
	_, writeErr := fmt.Fprint(cmd.ErrOrStderr(), details.String())
	return errors.Join(stepsErr, writeErr)
}
