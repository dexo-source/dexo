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

func newCLIPromoteRepository(t *testing.T) (local, remote string) {
	t.Helper()
	local, remote = newCLIStartRepository(t, "dev")
	seed := filepath.Join(filepath.Dir(local), "seed")
	cliTestGit(t, seed, "push", "origin", "dev:main")
	cliCommitFile(t, seed, "feature.txt", "ready feature\n")
	cliTestGit(t, seed, "push", "origin", "dev")
	return local, remote
}

func TestGitPromoteCommand(t *testing.T) {
	for _, mode := range []string{"default", "merge", "project_config", "explicit_flags"} {
		t.Run(mode, func(t *testing.T) {
			local, remote := newCLIPromoteRepository(t)
			seed := filepath.Join(filepath.Dir(local), "seed")
			dev := cliTestGit(t, remote, "rev-parse", "dev")
			args := []string{"git", "promote"}
			localMain, localDev, destination := "main", "dev", "origin/main"
			switch mode {
			case "merge":
				cliTestGit(t, seed, "switch", "-c", "main", "origin/main")
				cliCommitFile(t, seed, "main-only.txt", "main change\n")
				cliTestGit(t, seed, "push", "origin", "main")
			case "project_config":
				cliTestGit(t, seed, "push", "origin", "refs/remotes/origin/main:refs/heads/stable", "dev:integration")
				cliTestGit(t, local, "remote", "rename", "origin", "team")
				writeCLIProjectConfig(t, local, "git:\n  remote: team\n  branches:\n    main: stable\n    dev: integration\n")
				localMain, localDev, destination = "stable", "integration", "team/stable"
			case "explicit_flags":
				writeCLIProjectConfig(t, local, "git:\n  workflow: other-flow\n  remote: missing\n  branches:\n    main: production\n    dev: integration\n")
				args = append(args, "--workflow", "local-feature", "--remote", "origin", "--local-main", "trunk", "--remote-main", "main", "--local-dev", "develop", "--remote-dev", "dev", "-d")
				localMain, localDev = "trunk", "develop"
			}
			remoteMain := "main"
			if mode == "project_config" {
				remoteMain = "stable"
			}
			subdir := filepath.Join(local, "nested")
			if err := os.Mkdir(subdir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(subdir)
			output, diagnostics, err := executeGitConfigCommand(t, args, "")
			if err != nil || !strings.Contains(output, "已将 \""+localDev+"\" 合入 \""+localMain+"\"") || !strings.Contains(output, "推送到 "+destination) || !strings.Contains(output, "当前分支："+localMain) {
				t.Fatalf("应使用实际分支与远端完成 Promote: %s / %s / %v", output, diagnostics, err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != localMain || cliTestGit(t, local, "rev-parse", localMain) != cliTestGit(t, remote, "rev-parse", remoteMain) || cliTestGit(t, remote, "show", remoteMain+":feature.txt") != "ready feature" || cliTestGit(t, remote, "rev-parse", "dev") != dev {
				t.Fatal("应推送主干并停留在主干，不修改远端开发分支")
			}
			if mode == "merge" && cliTestGit(t, remote, "rev-parse", "main^2") != dev {
				t.Fatal("分叉时应使用普通合并，保留 dev 提交")
			}
		})
	}
}

func TestGitPromoteReportsConflictAndCanRetry(t *testing.T) {
	local, remote := newCLIPromoteRepository(t)
	seed := filepath.Join(filepath.Dir(local), "seed")
	cliTestGit(t, seed, "switch", "-c", "main", "origin/main")
	cliCommitFile(t, seed, "冲突 文件.txt", "main change\n")
	cliTestGit(t, seed, "switch", "dev")
	cliCommitFile(t, seed, "冲突 文件.txt", "dev change\n")
	cliTestGit(t, seed, "push", "origin", "main", "dev")
	before := cliTestGit(t, remote, "show-ref")
	t.Chdir(local)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "promote"}, "")
	var conflict *gitapp.ConflictError
	if !errors.As(err, &conflict) || output != "" || cliTestGit(t, remote, "show-ref") != before {
		t.Fatalf("合并冲突应停止推送并保留错误类型: %s / %s / %v", output, diagnostics, err)
	}
	for _, hint := range []string{"冲突 文件.txt", "merge 已暂停", "git merge --continue", "git merge --abort"} {
		if !strings.Contains(diagnostics, hint) {
			t.Fatalf("冲突提示缺少 %q: %s", hint, diagnostics)
		}
	}
	if strings.Contains(diagnostics, "推送 origin/main：已完成") || strings.Contains(diagnostics, "git rebase") {
		t.Fatal("不能误报已推送或提示其他 Git 操作")
	}
	if err := os.WriteFile(filepath.Join(local, "冲突 文件.txt"), []byte("resolved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cliTestGit(t, local, "add", "--", "冲突 文件.txt")
	cliTestGit(t, local, "-c", "core.editor=true", "merge", "--continue")
	resolved := cliTestGit(t, local, "rev-parse", "main")
	output, diagnostics, err = executeGitConfigCommand(t, []string{"git", "promote"}, "")
	if err != nil || !strings.Contains(output, "推送到 origin/main") || cliTestGit(t, remote, "rev-parse", "main") != resolved {
		t.Fatalf("原生 Git 处理冲突后应可重试: %s / %s / %v", output, diagnostics, err)
	}
}

func TestGitPromoteReportsPushFailureAndCanRetry(t *testing.T) {
	local, remote := newCLIPromoteRepository(t)
	before := cliTestGit(t, remote, "rev-parse", "main")
	cliWriteGitHook(t, remote, "pre-receive", "exit 1")
	t.Chdir(local)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "promote"}, "")
	if err == nil || output != "" || cliTestGit(t, remote, "rev-parse", "main") != before {
		t.Fatalf("推送失败不能误报完成或改变远端: %s / %s / %v", output, diagnostics, err)
	}
	for _, hint := range []string{"将开发分支合入主干", "推送 origin/main：未完成", "本地合并结果已保留", "dexo git promote 重试"} {
		if !strings.Contains(diagnostics, hint) {
			t.Fatalf("部分结果应包含 %q: %s", hint, diagnostics)
		}
	}
	if strings.Contains(diagnostics, "promote_dev_to_main") {
		t.Fatal("已完成步骤应使用可读标签")
	}
	localTip := cliTestGit(t, local, "rev-parse", "main")
	if err := os.Remove(filepath.Join(remote, "hooks", "pre-receive")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := executeGitConfigCommand(t, []string{"git", "promote"}, ""); err != nil || cliTestGit(t, remote, "rev-parse", "main") != localTip {
		t.Fatalf("解除阻碍后应推送保留的本地结果: %v", err)
	}
}

func TestGitPromoteCanceledBeforeWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	cmd := NewGitPromoteCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	if err := cmd.RunE(cmd, nil); !errors.Is(err, context.Canceled) || output.Len() != 0 {
		t.Fatalf("取消后不应执行操作或显示结果: %v / %s", err, output.String())
	}
}
