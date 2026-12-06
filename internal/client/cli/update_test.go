package cli

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestUpdateCommandParsing(t *testing.T) {
	for _, args := range [][]string{{"update", "--help"}, {"update", "extra"}, {"update", "--unknown"}} {
		root := NewRootCommand()
		root.AddCommand(NewSelfUpdateCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
		root.SetArgs(args)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		err := root.ExecuteContext(context.Background())
		if (args[1] == "--help") != (err == nil) {
			t.Fatalf("参数解析结果不符: %v", err)
		}
	}
}

func TestUpdateCommandRejectsDevelopmentBuild(t *testing.T) {
	if version != "dev" {
		t.Skip("只适用于未注入版本号的开发构建")
	}
	for _, args := range [][]string{{"update"}, {"update", "--prerelease"}} {
		root := NewRootCommand()
		root.AddCommand(NewSelfUpdateCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
		root.SetArgs(args)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "开发构建") {
			t.Fatalf("开发构建不能尝试覆盖自身: %v", err)
		}
	}
}
