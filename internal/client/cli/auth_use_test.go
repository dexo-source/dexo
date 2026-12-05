package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/iotest"

	"dexo/internal/client/model"
)

func TestPromptUseCredential(t *testing.T) {
	t.Setenv("TERM", "dumb")
	var prompts bytes.Buffer
	cmd := NewUseCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader("2\n"))
	cmd.SetErr(&prompts)
	credentials := []model.Credential{
		{Name: "personal", Platform: model.PlatformGitHub, Username: "alice"},
		{Name: "work", Platform: model.PlatformGitLab, Username: "bob"},
	}
	name, err := promptUseCredential(cmd, credentials)
	if err != nil || name != "work" {
		t.Fatalf("应返回所选凭据名称: %s / %v", name, err)
	}
	if !strings.Contains(prompts.String(), "work（gitlab / bob）") {
		t.Fatal("应展示名称、平台和账号")
	}
	name, err = promptUseCredential(cmd, nil)
	if name != "" || err == nil || !strings.Contains(err.Error(), "dexo auth add") {
		t.Fatalf("无凭据时应提示先添加: %s / %v", name, err)
	}
}

func TestAuthUseRequiresRepository(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		input string
	}{
		{name: "direct", args: []string{"auth", "use", "work"}},
		{name: "auth_menu", args: []string{"auth"}, input: "6\n"},
		{name: "root_menu", args: []string{}, input: "1\n6\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			t.Chdir(t.TempDir())
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			root := NewRootCommand()
			root.AddCommand(NewAuthCommand(logger))
			root.SetArgs(tc.args)
			root.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			err := root.ExecuteContext(context.Background())
			if err == nil || !strings.Contains(err.Error(), "Git 项目目录") {
				t.Fatalf("应在打开数据库前拒绝非 Git 目录: %v", err)
			}
		})
	}
}

func TestAuthUseParsing(t *testing.T) {
	for _, args := range [][]string{{"auth", "use", "--help"}, {"auth", "use", "one", "two"}, {"auth", "use", "--unknown"}} {
		root := NewRootCommand()
		root.AddCommand(NewAuthCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
		root.SetArgs(args)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		err := root.ExecuteContext(context.Background())
		if (args[2] == "--help") != (err == nil) {
			t.Fatalf("参数解析错误: %v / %v", args, err)
		}
	}
}
