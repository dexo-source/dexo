package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/iotest"

	gitapp "dexo/internal/client/app/git"
)

func TestDebugFlags(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		debug bool
	}{
		{name: "默认 Info"},
		{name: "开启 Debug", args: []string{"--debug"}, debug: true},
		{name: "简写开启 Debug", args: []string{"-d"}, debug: true},
		{name: "关闭 Debug", args: []string{"--debug=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd := NewRootCommand()
			if err := rootCmd.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			debug, err := rootCmd.Flags().GetBool("debug")
			if err != nil {
				t.Fatal(err)
			}
			if debug != tc.debug {
				t.Fatal("Debug 参数解析结果不符")
			}
		})
	}
}

func TestCommandParsing(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"--unknown"}, {"auth", "--help"}, {"auth", "extra"}, {"auth", "add", "--help"}, {"auth", "add", "extra"}, {"auth", "list", "--help"}, {"auth", "list", "extra"}, {"auth", "delete", "--help"}, {"auth", "delete", "extra"}, {"auth", "update", "--help"}, {"auth", "update", "extra"}, {"auth", "status", "--help"}, {"auth", "status", "extra"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			rootCmd := NewRootCommand()
			rootCmd.AddCommand(NewAuthCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			rootCmd.SetArgs(args)
			err := rootCmd.ExecuteContext(context.Background())
			if (args[len(args)-1] == "--help") != (err == nil) {
				t.Fatalf("命令返回结果不符: %v", err)
			}
		})
	}
}

func TestDebugFlagIsInherited(t *testing.T) {
	rootCmd := NewRootCommand()
	authCmd := NewAuthCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	rootCmd.AddCommand(authCmd)
	rootCmd.SetArgs([]string{"auth", "add", "--debug", "--help"})
	if err := rootCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	addCmd, _, err := rootCmd.Find([]string{"auth", "add"})
	if err != nil {
		t.Fatal(err)
	}
	debug, err := addCmd.Flags().GetBool("debug")
	if err != nil || !debug {
		t.Fatal("子命令应继承全局 Debug 参数")
	}
}

func TestRootMenuCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	root := NewRootCommand()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	root.AddCommand(NewAuthCommand(logger), NewGitCommand(logger))
	root.SetArgs([]string{})
	root.SetOut(&output)
	root.SetErr(io.Discard)
	if err := root.ExecuteContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消时应退出根菜单: %v", err)
	}
	if output.Len() != 0 {
		t.Fatal("取消根菜单不应输出操作结果")
	}
}

func TestRootMenuGit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "start_feature", input: "2\n1\n1\nlogin\n"},
		{name: "sync_error", input: "2\n2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			local, remote := newCLIStartRepository(t, "dev")
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			var output, prompts bytes.Buffer
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			root := NewRootCommand()
			root.AddCommand(NewAuthCommand(logger), NewGitCommand(logger))
			root.SetArgs([]string{})
			root.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			root.SetOut(&output)
			root.SetErr(&prompts)
			err := root.ExecuteContext(context.Background())
			if tc.name == "start_feature" {
				if err != nil {
					t.Fatal(err)
				}
				if cliTestGit(t, local, "branch", "--show-current") != "feat/login" ||
					!strings.Contains(output.String(), `已创建并切换到功能分支 "feat/login"`) {
					t.Fatalf("应从根菜单进入 Git 菜单并实际执行开始操作: %s", output.String())
				}
			} else if !errors.Is(err, gitapp.ErrUnsupportedTaskType) || output.Len() != 0 {
				t.Fatalf("根菜单应保留 Git 操作的原始错误: %v / %s", err, output.String())
			}
			for _, title := range []string{"选择功能", "Git 工作流（git）", "选择 Git 操作"} {
				if strings.Count(prompts.String(), title) != 1 {
					t.Fatalf("各级菜单应只展示一次并在操作后退出: %s", prompts.String())
				}
			}
			if cliTestGit(t, remote, "show-ref") != before {
				t.Fatal("这些菜单操作不应修改远端仓库")
			}
		})
	}
}
