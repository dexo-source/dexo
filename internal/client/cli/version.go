package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// version 由发布构建脚本通过 -ldflags -X 写入，源码运行时默认为 dev。
var version = "dev"

func NewVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "查看 Dexo 版本",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "dexo", version)
			return err
		},
	}
}
