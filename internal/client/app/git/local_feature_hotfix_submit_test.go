package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newHotfixSubmitFixture(t *testing.T) startFixture {
	t.Helper()
	f := newStartFixture(t)
	testGit(t, f.dir, "branch", "main")
	testGit(t, f.dir, "push", "origin", "main")
	testGit(t, f.dir, "tag", "v1.0.0")
	testGit(t, f.dir, "switch", "-c", "hotfix/login", "v1.0.0")
	return f
}

func writeHotfixTestFile(t *testing.T, dir, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalFeatureHotfixSubmitCommitsOnlyStagedChangesLocally(t *testing.T) {
	f := newHotfixSubmitFixture(t)
	base := testGit(t, f.dir, "rev-parse", "HEAD")
	tracking := testGit(t, f.dir, "rev-parse", "origin/dev")
	commitTestFile(t, f.seed, "team.txt", "remote development\n")
	testGit(t, f.seed, "push", "origin", "dev")
	remoteRefs := testGit(t, f.remote, "show-ref")
	writeHotfixTestFile(t, f.dir, "README.md", "staged fix\n")
	writeHotfixTestFile(t, f.dir, "新 文件.txt", "new fix\n")
	testGit(t, f.dir, "add", "--", "README.md", "新 文件.txt")
	writeHotfixTestFile(t, f.dir, "README.md", "staged fix\nunfinished work\n")
	writeHotfixTestFile(t, f.dir, "private.txt", "not selected\n")
	// 缺少可用远端配置也不应阻止本地提交，更不应读取项目网络凭据。
	workflow := testLocalFeature(f.dir, LocalFeatureConfig{Remote: "missing"})
	message := "fix: repair login\n\nKeep this repair isolated."
	result, err := workflow.Submit(context.Background(), SubmitInput{Message: message})
	if err != nil {
		t.Fatal(err)
	}
	if result.Type != TaskTypeHotfix || result.Branch != "hotfix/login" || result.CommitID == "" || len(result.IntegratedInto) != 0 || len(result.Pushes) != 0 || !slices.Contains(result.CompletedSteps, "commit_hotfix") {
		t.Fatalf("应只报告本地修复提交: %+v", result)
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != result.CommitID || testGit(t, f.dir, "rev-parse", "HEAD^") != base || testGit(t, f.dir, "log", "-1", "--format=%B") != message {
		t.Fatal("应生成一个包含指定说明的普通本地提交")
	}
	if testGit(t, f.dir, "show", "HEAD:README.md") != "staged fix" || testGit(t, f.dir, "show", "HEAD:新 文件.txt") != "new fix" || testGit(t, f.dir, "ls-tree", "--name-only", "HEAD", "private.txt") != "" {
		t.Fatal("只能提交所选的暂存内容，不能收集未暂存修改或未跟踪文件")
	}
	if status := testGit(t, f.dir, "status", "--porcelain"); !strings.Contains(status, "M README.md") || !strings.Contains(status, "?? private.txt") {
		t.Fatalf("应保留未选中的工作区修改: %s", status)
	}
	// 可以继续修复并再次 Submit，包括提交删除操作。
	testGit(t, f.dir, "add", "--", "README.md")
	testGit(t, f.dir, "rm", "--", "新 文件.txt")
	next, err := workflow.Submit(context.Background(), SubmitInput{Message: "fix: complete repair"})
	if err != nil || next.CommitID == "" || next.CommitID == result.CommitID || testGit(t, f.dir, "rev-parse", "HEAD^") != result.CommitID || testGit(t, f.dir, "ls-tree", "--name-only", "HEAD", "新 文件.txt") != "" {
		t.Fatalf("应支持继续创建本地修复提交: %+v / %v", next, err)
	}
	if testGit(t, f.dir, "branch", "--show-current") != "hotfix/login" || testGit(t, f.dir, "rev-parse", "main") != base || testGit(t, f.dir, "rev-parse", "dev") != base || testGit(t, f.dir, "rev-parse", "origin/dev") != tracking || testGit(t, f.remote, "show-ref") != remoteRefs {
		t.Fatal("不能切换分支、同步远端、修改 main/dev 或推送修复分支")
	}
}

func TestLocalFeatureHotfixSubmitRejectsInvalidState(t *testing.T) {
	for _, state := range []string{"empty_message", "no_staged", "only_unstaged", "busy", "hook_rejected", "protected_main", "protected_dev", "detached", "canceled"} {
		t.Run(state, func(t *testing.T) {
			f := newHotfixSubmitFixture(t)
			input := SubmitInput{Message: "fix: repair login"}
			cfg := LocalFeatureConfig{}
			if state != "no_staged" && state != "only_unstaged" {
				writeHotfixTestFile(t, f.dir, "README.md", "selected fix\n")
				testGit(t, f.dir, "add", "README.md")
			}
			var wantErr error
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch state {
			case "empty_message":
				input.Message = " \n\t"
			case "no_staged", "only_unstaged":
				wantErr = ErrNoStagedChanges
				if state == "only_unstaged" {
					writeHotfixTestFile(t, f.dir, "README.md", "not selected\n")
				}
			case "busy":
				if err := os.Mkdir(filepath.Join(f.dir, ".git", "rebase-merge"), 0700); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrOperationInProgress
			case "hook_rejected":
				writeTestHook(t, filepath.Join(f.dir, ".git"), "pre-commit", "exit 1")
			case "protected_main":
				cfg.LocalMainBranch, wantErr = "hotfix/login", ErrUnsupportedTaskType
			case "protected_dev":
				cfg.LocalDevBranch, wantErr = "hotfix/login", ErrUnsupportedTaskType
			case "detached":
				testGit(t, f.dir, "switch", "--detach")
				wantErr = ErrDetachedHEAD
			case "canceled":
				cancel()
				wantErr = context.Canceled
			}
			beforeRefs := testGit(t, f.dir, "show-ref")
			beforeStatus := testGit(t, f.dir, "status", "--porcelain")
			remoteRefs := testGit(t, f.remote, "show-ref")
			result, err := testLocalFeature(f.dir, cfg).Submit(ctx, input)
			if err == nil || (wantErr != nil && !errors.Is(err, wantErr)) {
				t.Fatalf("应拒绝无效状态: %+v / %v", result, err)
			}
			if result != nil && (result.CommitID != "" || slices.Contains(result.CompletedSteps, "commit_hotfix") || len(result.Pushes) != 0) {
				t.Fatalf("失败时不能报告已提交或已推送: %+v", result)
			}
			if testGit(t, f.dir, "show-ref") != beforeRefs || testGit(t, f.dir, "status", "--porcelain") != beforeStatus || testGit(t, f.remote, "show-ref") != remoteRefs {
				t.Fatal("失败时应保留提交历史、暂存内容及工作区")
			}
		})
	}
}

func TestLocalFeatureHotfixSubmitPreservesStashConflict(t *testing.T) {
	f := newHotfixSubmitFixture(t)
	writeHotfixTestFile(t, f.dir, "README.md", "stashed change\n")
	testGit(t, f.dir, "stash", "push", "--", "README.md")
	commitTestFile(t, f.dir, "README.md", "different repair\n")
	command := exec.Command("git", "-C", f.dir, "stash", "pop")
	if output, err := command.CombinedOutput(); err == nil {
		t.Fatalf("测试应制造 stash pop 冲突: %s", output)
	}
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	status := testGit(t, f.dir, "status", "--porcelain")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{Message: "fix: repair login"})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Files, []string{"README.md"}) || result.CommitID != "" {
		t.Fatalf("应返回未解决的冲突文件，不创建提交: %+v / %v", result, err)
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != before || testGit(t, f.dir, "status", "--porcelain") != status || testGit(t, f.dir, "stash", "list") == "" {
		t.Fatal("应保留 stash、冲突文件及原提交")
	}
}
