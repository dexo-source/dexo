package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func cliTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func newCLIStartRepository(t *testing.T, branch string) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	seed := filepath.Join(root, "seed")
	local := filepath.Join(root, "local")
	cliTestGit(t, root, "init", "--bare", "--initial-branch="+branch, remote)
	cliTestGit(t, root, "init", "--initial-branch="+branch, seed)
	cliTestGit(t, seed, "config", "user.name", "Dexo Test")
	cliTestGit(t, seed, "config", "user.email", "dexo@example.invalid")
	cliTestGit(t, seed, "commit", "--allow-empty", "-m", "initial")
	cliTestGit(t, seed, "remote", "add", "origin", remote)
	cliTestGit(t, seed, "push", "origin", branch)
	cliTestGit(t, root, "clone", remote, local)
	cliTestGit(t, local, "config", "user.name", "Dexo Test")
	cliTestGit(t, local, "config", "user.email", "dexo@example.invalid")
	return local, remote
}

func TestGitStartCommand(t *testing.T) {
	local, remote := newCLIStartRepository(t, "dev")
	t.Chdir(local)
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(logger))
	root.SetArgs([]string{"git", "start", "login", "--type", "feature"})
	root.SetOut(&output)
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cliTestGit(t, local, "branch", "--show-current") != "feat/login" ||
		cliTestGit(t, local, "rev-parse", "HEAD") != cliTestGit(t, local, "rev-parse", "dev") {
		t.Fatal("命令应调用工作流创建并切换功能分支")
	}
	if !strings.Contains(output.String(), `已创建并切换到功能分支 "feat/login"（基于 dev）`) {
		t.Fatalf("应展示创建结果: %s", output.String())
	}
	if cliTestGit(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev" {
		t.Fatal("start 不应推送功能分支")
	}
}

func TestGitStartCommandUsesBranchMapping(t *testing.T) {
	local, remote := newCLIStartRepository(t, "integration")
	cliTestGit(t, local, "remote", "add", "upstream", remote)
	t.Chdir(local)
	var output bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "start", "login", "--type", "feature", "--remote", "upstream", "--local-dev", "dev0", "--remote-dev", "integration", "-d"})
	root.SetOut(&output)
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cliTestGit(t, local, "rev-parse", "dev0") != cliTestGit(t, local, "rev-parse", "refs/remotes/upstream/integration") ||
		!strings.Contains(output.String(), "基于 dev0") {
		t.Fatal("应使用指定的远端与本地开发分支映射")
	}
}

func TestGitStartCommandReportsPartialResult(t *testing.T) {
	local, _ := newCLIStartRepository(t, "dev")
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "start", "login", "--type", "feature", "--remote", "missing"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	if err := root.ExecuteContext(context.Background()); err == nil {
		t.Fatal("fetch 失败应返回错误")
	}
	if output.Len() != 0 || !strings.Contains(diagnostics.String(), "已完成：仓库检查 → 工作区检查") ||
		strings.Contains(diagnostics.String(), "同步本地开发分支") {
		t.Fatalf("失败时应展示准确的已完成步骤，不能提示成功: %s / %s", output.String(), diagnostics.String())
	}
	if cliTestGit(t, local, "branch", "--show-current") != "dev" || cliTestGit(t, local, "branch", "--list", "feat/login") != "" {
		t.Fatal("fetch 失败后不应创建或切换分支")
	}
}

func TestGitStartCommandCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	command := NewGitStartCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	command.SetContext(ctx)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(io.Discard)
	if err := command.RunE(command, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应在表单或 Git 操作前停止: %v", err)
	}
	if output.Len() != 0 {
		t.Fatal("取消时不应展示成功结果")
	}
}

func TestGitCommandParsing(t *testing.T) {
	for _, args := range [][]string{
		{"git", "--help"}, {"git", "start", "--help"},
		{"git", "start", "login", "extra"}, {"git", "start", "--unknown"},
		{"git", "promote", "--help"}, {"git", "promote", "extra"}, {"git", "promote", "--unknown"},
		{"git", "sync", "--help"}, {"git", "sync", "extra"}, {"git", "sync", "--unknown"}, {"git", "finish", "--help"}, {"git", "finish", "extra"}, {"git", "finish", "--unknown"}, {"git", "status"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			root.SetArgs(args)
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			err := root.ExecuteContext(context.Background())
			if (args[len(args)-1] == "--help") != (err == nil) {
				t.Fatalf("命令解析结果不符: %v", err)
			}
		})
	}
}
