package cli

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"dexo/internal/client/app/update"

	"github.com/creativeprojects/go-selfupdate"
	"github.com/spf13/cobra"
)

func NewSelfUpdateCommand(logger *slog.Logger) *cobra.Command {
	var prerelease bool
	command := &cobra.Command{
		Use:   "update",
		Short: "从 GitHub Release 更新 Dexo 自身",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			manager, err := update.NewManager(prerelease, logger)
			if err != nil {
				return err
			}
			executable, err := selfupdate.ExecutablePath()
			if err != nil {
				return fmt.Errorf("获取当前程序路径失败: %w", err)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := withProgress(cmd, "正在检查并更新 Dexo…", func() (*update.Result, error) {
				return manager.Update(ctx, version, executable)
			})
			if err != nil {
				return err
			}
			if !result.Updated {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "当前版本 %s，无需更新。\n", result.Version)
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "已更新至 %s，请执行 dexo version 验证。\n", result.Version)
			return err
		},
	}
	command.Flags().BoolVar(&prerelease, "prerelease", false, "允许更新到测试版（仍会优先选择版本号更高的版本）")
	return command
}
