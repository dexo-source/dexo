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

const cliHotfixFile = "修复 文件.txt"

func newCLIHotfixFinishRepository(t *testing.T) (local, remote string) {
	t.Helper()
	local, remote = newCLIStartRepository(t, "dev")
	seed := filepath.Join(filepath.Dir(local), "seed")
	cliTestGit(t, seed, "tag", "v1.0.0")
	cliTestGit(t, seed, "switch", "-c", "main")
	cliCommitFile(t, seed, "main-only.txt", "not released\n")
	cliTestGit(t, seed, "push", "origin", "main", "--tags")
	cliTestGit(t, seed, "switch", "dev")
	cliCommitFile(t, seed, "dev-only.txt", "developing\n")
	cliTestGit(t, seed, "push", "origin", "dev")
	cliTestGit(t, local, "fetch", "origin", "tag", "v1.0.0")
	cliTestGit(t, local, "switch", "-c", "hotfix/login", "refs/tags/v1.0.0")
	cliCommitFile(t, local, cliHotfixFile, "first fix\n")
	cliCommitFile(t, local, cliHotfixFile, "final fix\n")
	return local, remote
}

func executeCLIHotfixFinish(t *testing.T, args []string, input string) (output, diagnostics string, err error) {
	t.Helper()
	var out, diag bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs(append([]string{"git", "finish"}, args...))
	root.SetIn(strings.NewReader(input))
	root.SetOut(&out)
	root.SetErr(&diag)
	err = root.ExecuteContext(context.Background())
	return out.String(), diag.String(), err
}

func TestGitFinishHotfixCommand(t *testing.T) {
	for _, state := range []string{"direct", "prompt", "delete_flag_ignored", "custom"} {
		t.Run(state, func(t *testing.T) {
			local, remote := newCLIHotfixFinishRepository(t)
			source := cliTestGit(t, local, "rev-parse", "hotfix/login")
			tags := cliTestGit(t, remote, "show-ref", "--tags")
			args := []string{"--base-tag", "v1.0.0"}
			var input string
			remoteName, localMain, remoteMain, localDev, remoteDev := "origin", "main", "main", "dev", "dev"
			switch state {
			case "prompt":
				t.Setenv("TERM", "dumb")
				args, input = nil, "v1.0.0\n"
			case "delete_flag_ignored":
				args = append(args, "--delete-branch")
			case "custom":
				seed := filepath.Join(filepath.Dir(local), "seed")
				cliTestGit(t, seed, "push", "origin", "main:stable", "dev:integration")
				cliTestGit(t, local, "remote", "rename", "origin", "team")
				remoteName, localMain, remoteMain, localDev, remoteDev = "team", "trunk", "stable", "develop", "integration"
				args = append(args, "--remote", remoteName, "--local-main", localMain, "--remote-main", remoteMain,
					"--local-dev", localDev, "--remote-dev", remoteDev, "-d")
			}
			// 服务端验证 hotfix 必须先于两个目标分支推送。
			cliWriteGitHook(t, remote, "pre-receive", "while read old new ref; do\n"+
				"  case \"$ref\" in refs/heads/"+remoteMain+"|refs/heads/"+remoteDev+") git show-ref --verify --quiet refs/heads/hotfix/login || exit 1 ;; esac\ndone")
			t.Chdir(local)
			output, diagnostics, err := executeCLIHotfixFinish(t, args, input)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{`修复分支 "hotfix/login" 同步完成`, "修复提交已同步到本地分支：" + localMain + "、" + localDev,
				"已推送：" + remoteName + "/hotfix/login、" + remoteName + "/" + remoteDev + "、" + remoteName + "/" + remoteMain,
				"本地和远端修复分支均已保留"} {
				if !strings.Contains(output, text) {
					t.Fatalf("成功输出应包含 %q: %s", text, output)
				}
			}
			if strings.Contains(diagnostics, "是否删除") || strings.Contains(output, "发布成功") {
				t.Fatal("hotfix Finish 不应询问删除分支或声称已经发布")
			}
			if state == "prompt" && !strings.Contains(diagnostics, "修复起点 Tag") {
				t.Fatal("未传 base-tag 时应提示输入原始 Tag")
			}
			if state != "prompt" && diagnostics != "" {
				t.Fatalf("传入 base-tag 后不应交互: %s", diagnostics)
			}
			if cliTestGit(t, local, "rev-parse", "hotfix/login") != source || cliTestGit(t, remote, "rev-parse", "hotfix/login") != source || cliTestGit(t, remote, "show-ref", "--tags") != tags {
				t.Fatal("应保留原始本地和远端修复分支，且不发布新 Tag")
			}
			if cliTestGit(t, local, "branch", "--show-current") != "hotfix/login" {
				t.Fatal("成功后应切回原修复分支")
			}
			for localBranch, remoteBranch := range map[string]string{localMain: remoteMain, localDev: remoteDev} {
				if cliTestGit(t, local, "rev-parse", localBranch) != cliTestGit(t, remote, "rev-parse", remoteBranch) || cliTestGit(t, remote, "show", remoteBranch+":"+cliHotfixFile) != "final fix" {
					t.Fatal("两个目标分支都应完成修复提交的集成和推送")
				}
			}
			if cliTestGit(t, remote, "ls-tree", "--name-only", remoteMain, "dev-only.txt") != "" || cliTestGit(t, remote, "ls-tree", "--name-only", remoteDev, "main-only.txt") != "" {
				t.Fatal("只应同步修复提交，不应互相带入两个目标分支的其他功能")
			}
		})
	}
}

func TestGitFinishHotfixReportsPushFailures(t *testing.T) {
	for _, target := range []string{"hotfix/login", "main", "dev"} {
		t.Run(target, func(t *testing.T) {
			local, remote := newCLIHotfixFinishRepository(t)
			cliWriteGitHook(t, remote, "pre-receive", "while read old new ref; do\n  if [ \"$ref\" = refs/heads/"+target+" ]; then exit 1; fi\ndone")
			t.Chdir(local)
			output, diagnostics, err := executeCLIHotfixFinish(t, []string{"--base-tag", "v1.0.0"}, "")
			if err == nil || output != "" || !strings.Contains(diagnostics, "推送 origin/"+target+"：未完成") || !strings.Contains(diagnostics, `本地修复分支 "hotfix/login" 已保留`) {
				t.Fatalf("应准确展示失败并保留分支: %s / %s / %v", output, diagnostics, err)
			}
			if strings.Contains(diagnostics, " →  → ") || strings.Contains(diagnostics, "cherry_pick_") || strings.Contains(diagnostics, "push_hotfix_branch") {
				t.Fatalf("已完成步骤应使用可读标签: %s", diagnostics)
			}
			if target == "hotfix/login" {
				if strings.Contains(diagnostics, "推送 origin/main") || strings.Contains(diagnostics, "远端修复分支") {
					t.Fatal("hotfix 推送失败时不能声称远端分支已保留或已处理 main")
				}
			} else {
				if !strings.Contains(diagnostics, "推送 origin/hotfix/login：已完成") || !strings.Contains(diagnostics, "远端修复分支 origin/hotfix/login 已保留") ||
					cliTestGit(t, local, "rev-parse", "hotfix/login") != cliTestGit(t, remote, "rev-parse", "hotfix/login") {
					t.Fatal("后续推送失败时应报告已经成功的 hotfix 推送")
				}
			}
			if target == "dev" {
				if strings.Contains(diagnostics, "推送 origin/main") || !strings.Contains(diagnostics, "同步修复到 main") || !strings.Contains(diagnostics, "同步修复到 dev") {
					t.Fatalf("dev 推送失败时两侧已本地集成，但 main 尚未推送: %s", diagnostics)
				}
				main := cliTestGit(t, local, "rev-parse", "main")
				dev := cliTestGit(t, local, "rev-parse", "dev")
				if err := os.Remove(filepath.Join(remote, "hooks", "pre-receive")); err != nil {
					t.Fatal(err)
				}
				cliTestGit(t, local, "switch", "hotfix/login")
				if _, _, retryErr := executeCLIHotfixFinish(t, []string{"--base-tag", "v1.0.0"}, ""); retryErr != nil {
					t.Fatal(retryErr)
				}
				if cliTestGit(t, remote, "rev-parse", "main") != main || cliTestGit(t, remote, "rev-parse", "dev") != dev {
					t.Fatal("重试不能重复应用已经集成的修复提交")
				}
			}
			if target == "main" && !strings.Contains(diagnostics, "推送 origin/dev：已完成") {
				t.Fatal("main 推送失败时应报告 dev 已推送")
			}
		})
	}
}

func TestGitFinishHotfixReportsCherryPickConflict(t *testing.T) {
	for _, target := range []string{"main", "dev"} {
		t.Run(target, func(t *testing.T) {
			local, remote := newCLIHotfixFinishRepository(t)
			seed := filepath.Join(filepath.Dir(local), "seed")
			cliTestGit(t, seed, "switch", target)
			cliCommitFile(t, seed, cliHotfixFile, "conflicting change\n")
			cliTestGit(t, seed, "push", "origin", target)
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			output, diagnostics, err := executeCLIHotfixFinish(t, []string{"--base-tag", "v1.0.0"}, "")
			var conflict *gitapp.ConflictError
			if !errors.As(err, &conflict) || output != "" {
				t.Fatalf("应保留冲突错误类型且不显示完成: %s / %v", output, err)
			}
			for _, text := range []string{cliHotfixFile, "cherry-pick 已暂停", "git cherry-pick --continue", "git cherry-pick --abort"} {
				if !strings.Contains(diagnostics, text) {
					t.Fatalf("冲突输出应包含 %q: %s", text, diagnostics)
				}
			}
			if strings.Contains(diagnostics, "git rebase") || strings.Contains(diagnostics, "同步修复到 "+target) || strings.Contains(diagnostics, "推送 origin/") || cliTestGit(t, remote, "show-ref") != before {
				t.Fatal("不能将失败的 cherry-pick 标为完成，也不能推送任何分支")
			}
			if target == "dev" && !strings.Contains(diagnostics, "同步修复到 main") {
				t.Fatal("dev 冲突时应报告 main 已完成本地集成")
			}
			if _, _, retryErr := executeCLIHotfixFinish(t, nil, ""); !errors.Is(retryErr, gitapp.ErrOperationInProgress) {
				t.Fatalf("冲突未处理时应在交互前停止并保留现场: %v", retryErr)
			}
		})
	}
}

func TestGitFinishHotfixEmptyBaseTag(t *testing.T) {
	local, remote := newCLIHotfixFinishRepository(t)
	before := cliTestGit(t, remote, "show-ref")
	t.Chdir(local)
	output, diagnostics, err := executeCLIHotfixFinish(t, []string{"--base-tag="}, "")
	if err == nil || !strings.Contains(err.Error(), "BaseTag") || output != "" || !strings.Contains(diagnostics, "本地修复分支") || cliTestGit(t, remote, "show-ref") != before {
		t.Fatalf("空 base-tag 必须在推送前拒绝并保留分支: %s / %s / %v", output, diagnostics, err)
	}
}

func TestGitFinishRejectsUnsupportedBranchBeforePrompt(t *testing.T) {
	for _, state := range []string{"dev", "detached", "not_repository"} {
		t.Run(state, func(t *testing.T) {
			local, _ := newCLIStartRepository(t, "dev")
			if state == "detached" {
				cliTestGit(t, local, "switch", "--detach")
			}
			if state == "not_repository" {
				local = t.TempDir()
			}
			t.Chdir(local)
			output, diagnostics, err := executeCLIHotfixFinish(t, nil, "")
			if err == nil || output != "" || diagnostics != "" {
				t.Fatalf("无效仓库或分支应在询问前停止: %s / %s / %v", output, diagnostics, err)
			}
		})
	}
}
