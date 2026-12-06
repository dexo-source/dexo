// Package cli 负责命令解析和终端交互。
package cli

import (
	"context"
	"errors"
	"fmt"

	gitapp "dexo/internal/client/app/git"
	"dexo/internal/client/logx"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// Execute 执行命令，并管理本次执行的日志生命周期。
func Execute(ctx context.Context, args []string) (err error) {
	rootCmd := NewRootCommand()
	// 保证 nil 表示没有参数，而不是由 Cobra 回退到读取进程参数。
	rootCmd.SetArgs(append([]string{}, args...))
	// 先解析全局日志参数，子命令在 Logger 创建后组装。
	rootCmd.FParseErrWhitelist.UnknownFlags = true
	if err := rootCmd.ParseFlags(args); err != nil {
		return err
	}
	// 子命令自己的参数交给完整命令树校验，不能在这里被根命令拒绝。
	rootCmd.FParseErrWhitelist.UnknownFlags = false
	showVersion, err := rootCmd.Flags().GetBool("version")
	if err != nil {
		return err
	}
	// 版本查询只输出构建信息，不依赖可写的日志目录。
	if showVersion || rootCmd.Flags().Arg(0) == "version" {
		return rootCmd.ExecuteContext(ctx)
	}
	debug, err := rootCmd.Flags().GetBool("debug")
	if err != nil {
		return err
	}
	logger, closer, err := logx.Open(logx.Options{Debug: debug})
	if err != nil {
		return fmt.Errorf("初始化日志失败: %w", err)
	}
	defer func() {
		var commandErr *gitapp.CommandError
		if ctx.Err() == nil && errors.As(err, &commandErr) {
			logger.ErrorContext(ctx, "Git 命令执行失败", "module", "git", "project_dir", commandErr.Dir,
				"operation", commandErr.Operation, "error", commandErr.Err, "git_stderr", commandErr.Stderr)
		}
		if closeErr := closer.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("关闭日志失败: %w", closeErr))
		}
	}()
	logger.DebugContext(ctx, "日志初始化完成")
	rootCmd.AddCommand(NewInitCommand(logger), NewAuthCommand(logger), NewGitCommand(logger), NewSelfUpdateCommand(logger))
	return rootCmd.ExecuteContext(ctx)
}

// NewRootCommand 创建根命令及全局参数。
func NewRootCommand() *cobra.Command {
	rootCmd := &cobra.Command{
		Use:           "dexo",
		Version:       version,
		Short:         "简化开发与发布的命令行工具",
		Long:          "Dexo 通过交互操作和项目配置，简化日常 Git 工作流与项目发布。",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRoot(cmd)
		},
	}
	rootCmd.PersistentFlags().BoolP("debug", "d", false, "启用 Debug 日志，输出到控制台和日志文件")
	rootCmd.InitDefaultHelpFlag()
	rootCmd.SetVersionTemplate("dexo {{.Version}}\n")
	rootCmd.InitDefaultVersionFlag()
	rootCmd.AddCommand(NewVersionCommand())
	return rootCmd
}

func runRoot(cmd *cobra.Command) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	var module string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择功能").Options(
			huh.NewOption("凭据管理（auth）", "auth"),
			huh.NewOption("Git 工作流（git）", "git"),
			huh.NewOption("项目初始化（init）", "init"),
		).Value(&module),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("选择功能中断: %w", err)
	}
	selected, _, err := cmd.Find([]string{module})
	if err != nil {
		return err
	}
	if selected == cmd || selected.RunE == nil {
		return errors.New("未选择有效的功能")
	}
	selected.SetContext(cmd.Context())
	return selected.RunE(selected, nil)
}
