package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	gitapp "dexo/internal/client/app/git"
)

func TestGitMenu(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  string
		branch string
		result string
	}{
		{name: "start_feature", input: "1\n1\nlogin\n", branch: "feat/login", result: `已创建并切换到功能分支 "feat/login"`},
		{name: "start_hotfix", input: "1\n2\nlogin\n", branch: "hotfix/login", result: `已创建并切换到修复分支 "hotfix/login"（基于 Tag v1.0.0）`},
		{name: "sync", input: "2\n", branch: "feat/login", result: `功能分支 "feat/login" 已同步到开发分支 "dev"`},
		{name: "submit_feature", input: "3\n", branch: "feat/login", result: "已集成并推送到 origin/dev"},
		{name: "finish_feature", input: "4\nn\n", branch: "dev", result: "本地功能分支已保留"},
		{name: "finish_hotfix", input: "4\nv1.0.0\n", branch: "hotfix/login", result: "本地和远端修复分支均已保留"},
		{name: "promote", input: "5\n", branch: "main", result: `已将 "dev" 合入 "main"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			var local, remote string
			if tc.name == "finish_hotfix" {
				local, remote = newCLIHotfixFinishRepository(t)
			} else if tc.name == "promote" {
				local, remote = newCLIPromoteRepository(t)
			} else {
				local, remote = newCLIStartRepository(t, "dev")
			}
			switch tc.name {
			case "start_hotfix":
				cliTestGit(t, local, "tag", "v1.0.0")
				cliTestGit(t, local, "push", "origin", "v1.0.0")
			case "sync", "submit_feature", "finish_feature":
				cliTestGit(t, local, "switch", "-c", "feat/login")
				cliCommitFile(t, local, "feature.txt", "feature\n")
				seed := filepath.Join(filepath.Dir(local), "seed")
				cliCommitFile(t, seed, "remote.txt", "remote\n")
				cliTestGit(t, seed, "push", "origin", "dev")
			}
			remoteBefore := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			var output, prompts bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			root.SetArgs([]string{"git", "-d"})
			// 多个表单连续读取时，按字节输入，模拟逐步操作，避免测试输入被提前缓冲。
			root.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			root.SetOut(&output)
			root.SetErr(&prompts)
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), tc.result) || strings.Count(prompts.String(), "选择 Git 操作") != 1 ||
				cliTestGit(t, local, "branch", "--show-current") != tc.branch {
				t.Fatalf("菜单应执行选中操作并返回: %s / %s", output.String(), prompts.String())
			}
			switch tc.name {
			case "start_feature", "start_hotfix", "sync":
				if cliTestGit(t, remote, "show-ref") != remoteBefore {
					t.Fatal("开始和同步操作不应推送任何引用")
				}
				if tc.name == "sync" && cliTestGit(t, local, "rev-parse", "HEAD^") != cliTestGit(t, remote, "rev-parse", "dev") {
					t.Fatal("菜单同步应实际 rebase 当前功能分支")
				}
			case "finish_feature", "submit_feature":
				if cliTestGit(t, local, "rev-parse", "feat/login") != cliTestGit(t, remote, "rev-parse", "dev") {
					t.Fatal("菜单完成操作应推送集成结果并按选择保留功能分支")
				}
			case "promote":
				if cliTestGit(t, remote, "rev-parse", "main") != cliTestGit(t, remote, "rev-parse", "dev") || cliTestGit(t, local, "rev-parse", "main") != cliTestGit(t, remote, "rev-parse", "main") {
					t.Fatal("菜单提升操作应实际合入并推送主干")
				}
			case "finish_hotfix":
				if cliTestGit(t, local, "rev-parse", "hotfix/login") != cliTestGit(t, remote, "rev-parse", "hotfix/login") {
					t.Fatal("菜单完成修复应推送并保留本地和远端修复分支")
				}
				for _, branch := range []string{"main", "dev"} {
					if cliTestGit(t, remote, "show", branch+":"+cliHotfixFile) != "final fix" {
						t.Fatal("修复提交应同步到两个远端目标分支")
					}
				}
			}
		})
	}
}

func TestGitMenuCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output, prompts bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git"})
	root.SetOut(&output)
	root.SetErr(&prompts)
	if err := root.ExecuteContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应在菜单和业务操作前退出: %v", err)
	}
	if output.Len() != 0 || prompts.Len() != 0 {
		t.Fatal("已取消时不应展示菜单或结果")
	}
}

func TestGitMenuPropagatesOperationError(t *testing.T) {
	t.Setenv("TERM", "dumb")
	local, remote := newCLIStartRepository(t, "dev")
	before := cliTestGit(t, remote, "show-ref")
	t.Chdir(local)
	var output, prompts bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git"})
	root.SetIn(strings.NewReader("2\n"))
	root.SetOut(&output)
	root.SetErr(&prompts)
	if err := root.ExecuteContext(context.Background()); !errors.Is(err, gitapp.ErrUnsupportedTaskType) {
		t.Fatalf("菜单应保留所选操作的原始错误: %v", err)
	}
	if output.Len() != 0 || cliTestGit(t, remote, "show-ref") != before || cliTestGit(t, local, "branch", "--show-current") != "dev" {
		t.Fatal("失败时不应显示成功或改变分支")
	}
}
