package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestAddCanceledBeforeSubmission(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cmd := NewAddCommand(logger)
	cmd.SetArgs([]string{})
	cmd.SetContext(ctx)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&output)
	cmd.SetErr(io.Discard)
	if err := cmd.RunE(cmd, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("取消输入应终止添加")
	}
	if output.Len() != 0 {
		t.Fatal("取消输入不应打开数据库或输出添加成功提示")
	}
}

func TestAuthCommandsCanceledBeforeDatabaseInitialization(t *testing.T) {
	for _, name := range []string{"", "list", "delete", "update", "status", "use"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var output bytes.Buffer
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			root := NewRootCommand()
			root.AddCommand(NewAuthCommand(logger))
			args := []string{"auth"}
			if name != "" {
				args = append(args, name)
			}
			root.SetArgs(args)
			root.SetOut(&output)
			root.SetErr(io.Discard)
			if err := root.ExecuteContext(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("已取消时应终止命令: %v", err)
			}
			if output.Len() != 0 {
				t.Fatal("取消命令不应输出结果")
			}
		})
	}
}
