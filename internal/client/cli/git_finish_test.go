package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gitapp "dexo/internal/client/app/git"
)

func cliWriteGitHook(t *testing.T, gitDir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(gitDir, "hooks", name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func cliShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func TestGitFinishCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		delete bool
		custom bool
	}{
		{name: "keep"}, {name: "delete", delete: true}, {name: "custom", delete: true, custom: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remoteBranch, localBranch, remoteName := "dev", "dev", "origin"
			if tc.custom {
				remoteBranch, localBranch, remoteName = "integration", "develop", "upstream"
			}
			local, remote := newCLIStartRepository(t, remoteBranch)
			cliTestGit(t, local, "switch", "-c", "feat/login")
			cliCommitFile(t, local, "feature.txt", "feature\n")
			t.Chdir(local)
			var output bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			args := []string{"git", "finish", "--delete-branch=false"}
			state := "保留"
			if tc.delete {
				args = []string{"git", "finish", "--delete-branch"}
				state = "删除"
			}
			if tc.custom {
				cliTestGit(t, local, "remote", "add", remoteName, remote)
				args = append(args, "--remote", remoteName, "--local-dev", localBranch, "--remote-dev", remoteBranch)
			}
			root.SetArgs(args)
			root.SetOut(&output)
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != localBranch ||
				cliTestGit(t, local, "rev-parse", localBranch) != cliTestGit(t, remote, "rev-parse", remoteBranch) {
				t.Fatal("命令应合入并推送开发分支，最终留在开发分支上")
			}
			exists := cliTestGit(t, local, "branch", "--list", "feat/login") != ""
			if exists == tc.delete || !strings.Contains(output.String(), "本地功能分支已"+state) ||
				!strings.Contains(output.String(), "推送到 "+remoteName+"/"+remoteBranch) {
				t.Fatalf("应按明确选择清理分支并展示结果: %s", output.String())
			}
			if cliTestGit(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/"+remoteBranch {
				t.Fatal("不应推送功能分支")
			}
		})
	}
}

func TestGitFinishCommandReportsPushFailure(t *testing.T) {
	local, remote := newCLIStartRepository(t, "dev")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	cliCommitFile(t, local, "feature.txt", "feature\n")
	feature := cliTestGit(t, local, "rev-parse", "HEAD")
	before := cliTestGit(t, remote, "rev-parse", "dev")
	cliWriteGitHook(t, remote, "pre-receive", "exit 1")
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "finish", "--delete-branch"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	if err := root.ExecuteContext(context.Background()); err == nil {
		t.Fatal("远端拒绝推送时应返回错误")
	}
	for _, text := range []string{"合入开发分支", "已合入本地开发分支：dev", "推送 origin/dev：未完成", `本地功能分支 "feat/login" 已保留`} {
		if !strings.Contains(diagnostics.String(), text) {
			t.Fatalf("失败输出应包含 %q: %s", text, diagnostics.String())
		}
	}
	if output.Len() != 0 || cliTestGit(t, local, "rev-parse", "feat/login") != feature ||
		cliTestGit(t, local, "rev-parse", "dev") != feature || cliTestGit(t, remote, "rev-parse", "dev") != before {
		t.Fatal("不能显示完成，且应保留本地集成和功能分支，不改写远端")
	}
}

func TestGitFinishCommandReportsConflict(t *testing.T) {
	local, remote := newCLIStartRepository(t, "dev")
	seed := filepath.Join(filepath.Dir(local), "seed")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	cliCommitFile(t, local, "冲突 文件.txt", "feature\n")
	cliCommitFile(t, seed, "冲突 文件.txt", "remote\n")
	cliTestGit(t, seed, "push", "origin", "dev")
	before := cliTestGit(t, remote, "rev-parse", "dev")
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "finish", "--delete-branch"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	var conflict *gitapp.ConflictError
	if err := root.ExecuteContext(context.Background()); !errors.As(err, &conflict) {
		t.Fatalf("应保留冲突错误类型: %v", err)
	}
	for _, text := range []string{"冲突 文件.txt", "git rebase --continue", "git rebase --abort", "已保留"} {
		if !strings.Contains(diagnostics.String(), text) {
			t.Fatalf("冲突输出应包含 %q: %s", text, diagnostics.String())
		}
	}
	if output.Len() != 0 || cliTestGit(t, local, "branch", "--list", "feat/login") == "" ||
		cliTestGit(t, remote, "rev-parse", "dev") != before {
		t.Fatal("冲突时不应删除分支、推送或显示完成")
	}
	busy, err := gitapp.NewClient(local).OperationInProgress(context.Background())
	if err != nil || !busy {
		t.Fatal("应保留 Git rebase 冲突现场")
	}
}

func TestGitFinishCommandReportsCleanupFailureAfterPush(t *testing.T) {
	local, remote := newCLIStartRepository(t, "dev")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	cliCommitFile(t, local, "feature.txt", "feature\n")
	feature := cliTestGit(t, local, "rev-parse", "HEAD")
	cliTestGit(t, local, "switch", "-c", "future-work")
	cliCommitFile(t, local, "later.txt", "not integrated\n")
	future := cliTestGit(t, local, "rev-parse", "HEAD")
	cliTestGit(t, local, "switch", "feat/login")
	cliWriteGitHook(t, remote, "post-receive",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+cliShellQuote(local)+" update-ref refs/heads/feat/login "+cliShellQuote(future))
	t.Chdir(local)
	var output, diagnostics bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "finish", "--delete-branch"})
	root.SetOut(&output)
	root.SetErr(&diagnostics)
	if err := root.ExecuteContext(context.Background()); !errors.Is(err, gitapp.ErrBranchNotIntegrated) {
		t.Fatalf("清理未完成时应保留原始错误: %v", err)
	}
	if output.Len() != 0 || !strings.Contains(diagnostics.String(), "推送 origin/dev：已完成") ||
		!strings.Contains(diagnostics.String(), "已保留") || strings.Contains(diagnostics.String(), "推送 origin/dev：未完成") {
		t.Fatalf("应区分推送成功和清理失败: %s", diagnostics.String())
	}
	if cliTestGit(t, remote, "rev-parse", "dev") != feature || cliTestGit(t, local, "rev-parse", "feat/login") != future {
		t.Fatal("应保留已推送成果和功能分支上的新提交")
	}
}

func TestGitFinishCommandCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	command := NewGitFinishCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	command.SetContext(ctx)
	var output, diagnostics bytes.Buffer
	command.SetOut(&output)
	command.SetErr(&diagnostics)
	if err := command.RunE(command, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应在询问和 Git 操作前停止: %v", err)
	}
	if output.Len() != 0 || diagnostics.Len() != 0 {
		t.Fatal("取消时不应展示完成结果")
	}
}
