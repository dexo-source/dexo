package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	gitapp "dexo/internal/client/app/git"
)

func cliCommitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cliTestGit(t, dir, "add", "--", name)
	cliTestGit(t, dir, "commit", "-m", "update "+name)
}

func TestGitSyncCommand(t *testing.T) {
	for _, custom := range []bool{false, true} {
		name, remoteBranch, localBranch := "default", "dev", "dev"
		if custom {
			name, remoteBranch, localBranch = "custom", "integration", "develop"
		}
		t.Run(name, func(t *testing.T) {
			local, remote := newCLIStartRepository(t, remoteBranch)
			seed := filepath.Join(filepath.Dir(local), "seed")
			cliTestGit(t, local, "switch", "-c", "feat/login")
			cliCommitFile(t, local, "feature.txt", "feature\n")
			cliCommitFile(t, seed, "remote.txt", "remote\n")
			cliTestGit(t, seed, "push", "origin", remoteBranch)
			remoteCommit := cliTestGit(t, seed, "rev-parse", "HEAD")
			t.Chdir(local)
			var output bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			args := []string{"git", "sync"}
			if custom {
				cliTestGit(t, local, "remote", "add", "upstream", remote)
				args = append(args, "--remote", "upstream", "--local-dev", localBranch, "--remote-dev", remoteBranch)
			}
			root.SetArgs(args)
			root.SetOut(&output)
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != "feat/login" ||
				cliTestGit(t, local, "rev-parse", localBranch) != remoteCommit || cliTestGit(t, local, "rev-parse", "HEAD^") != remoteCommit {
				t.Fatal("命令应同步开发分支并 rebase 当前功能分支")
			}
			if !strings.Contains(output.String(), `功能分支 "feat/login" 已同步到开发分支 "`+localBranch+`"`) {
				t.Fatalf("应展示同步结果: %s", output.String())
			}
			if cliTestGit(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/"+remoteBranch {
				t.Fatal("同步命令不应推送功能分支")
			}
		})
	}
}

func TestGitSyncCommandWithoutUpdates(t *testing.T) {
	local, _ := newCLIStartRepository(t, "dev")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	cliCommitFile(t, local, "feature.txt", "feature\n")
	before := cliTestGit(t, local, "rev-parse", "HEAD")
	t.Chdir(local)
	var output bytes.Buffer
	command := NewGitSyncCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	command.SetArgs([]string{})
	command.SetOut(&output)
	if err := command.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "无需更新") || cliTestGit(t, local, "rev-parse", "HEAD") != before {
		t.Fatalf("没有更新时应说明无需更新，不改写提交: %s", output.String())
	}
}

func TestGitSyncCommandReportsConflict(t *testing.T) {
	local, _ := newCLIStartRepository(t, "dev")
	seed := filepath.Join(filepath.Dir(local), "seed")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	name := "冲突 文件.txt"
	cliCommitFile(t, local, name, "feature\n")
	cliCommitFile(t, seed, name, "remote\n")
	cliTestGit(t, seed, "push", "origin", "dev")
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "sync"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	err := root.ExecuteContext(context.Background())
	var conflict *gitapp.ConflictError
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Files, []string{name}) {
		t.Fatalf("应保留冲突错误和文件列表: %v", err)
	}
	for _, text := range []string{"同步本地开发分支", "切回功能分支", name, "git rebase --continue", "git rebase --abort"} {
		if !strings.Contains(diagnostics.String(), text) {
			t.Fatalf("冲突输出应包含 %q: %s", text, diagnostics.String())
		}
	}
	if output.Len() != 0 || strings.Contains(diagnostics.String(), "整理功能提交") {
		t.Fatal("冲突时不能显示成功或将 rebase 标记为完成")
	}
	busy, err := gitapp.NewClient(local).OperationInProgress(context.Background())
	if err != nil || !busy {
		t.Fatal("应保留原生 Git rebase 冲突现场")
	}
}

func TestGitSyncCommandReportsFetchFailure(t *testing.T) {
	local, _ := newCLIStartRepository(t, "dev")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	before := cliTestGit(t, local, "rev-parse", "HEAD")
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "sync", "--remote", "missing"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	if err := root.ExecuteContext(context.Background()); err == nil {
		t.Fatal("fetch 失败应返回错误")
	}
	if output.Len() != 0 || !strings.Contains(diagnostics.String(), "已完成：仓库检查 → 工作区检查") ||
		cliTestGit(t, local, "rev-parse", "HEAD") != before || cliTestGit(t, local, "branch", "--show-current") != "feat/login" {
		t.Fatal("失败时应报告已完成步骤，保留原分支且不展示成功结果")
	}
}

func TestGitSyncCommandCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	command := NewGitSyncCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	command.SetContext(ctx)
	var output, diagnostics bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&diagnostics)
	if err := command.RunE(command, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应在 Git 操作前停止: %v", err)
	}
	if output.Len() != 0 || diagnostics.Len() != 0 {
		t.Fatal("取消时不应展示同步结果")
	}
}
