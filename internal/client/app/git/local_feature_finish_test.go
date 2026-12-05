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

func writeTestHook(t *testing.T, gitDir, name, body string) string {
	t.Helper()
	path := filepath.Join(gitDir, "hooks", name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuoteTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func TestLocalFeatureFinishIntegratesPushesAndOptionallyDeletes(t *testing.T) {
	for _, deleteBranch := range []bool{false, true} {
		name := "keep"
		if deleteBranch {
			name = "delete"
		}
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			main := testGit(t, f.dir, "rev-parse", "dev")
			testGit(t, f.dir, "branch", "main")
			testGit(t, f.dir, "push", "origin", "main")
			testGit(t, f.dir, "branch", "dev0", "dev")
			testGit(t, f.dir, "switch", "-c", "feat/login", "dev0")
			commitTestFile(t, f.dir, "feature.txt", "feature\n")
			testGit(t, f.dir, "tag", "-a", "local-only", "-m", "keep local")
			// 用户配置不能让 Finish 顺带推送功能分支、标签或其他引用。
			testGit(t, f.dir, "config", "remote.origin.push", "refs/heads/feat/login:refs/heads/unwanted")
			testGit(t, f.dir, "config", "remote.origin.mirror", "true")
			testGit(t, f.dir, "config", "push.followTags", "true")
			commitTestFile(t, f.seed, "remote.txt", "remote\n")
			testGit(t, f.seed, "push", "origin", "dev")
			remoteBase := testGit(t, f.seed, "rev-parse", "HEAD")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{LocalDevBranch: "dev0"}).Finish(context.Background(), FinishInput{DeleteBranch: deleteBranch})
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("%v\n%s", err, exitErr.Stderr)
				}
				t.Fatal(err)
			}
			if result.Type != TaskTypeFeature || result.Branch != "feat/login" || !slices.Equal(result.IntegratedInto, []string{"dev0"}) || result.BranchDeleted != deleteBranch {
				t.Fatalf("完成结果不符: %+v", result)
			}
			if len(result.Pushes) != 1 || result.Pushes[0].Remote != "origin" || result.Pushes[0].Branch != "dev" || !result.Pushes[0].Pushed {
				t.Fatalf("应报告准确的远端推送目标和结果: %+v", result.Pushes)
			}
			if testGit(t, f.dir, "branch", "--show-current") != "dev0" ||
				testGit(t, f.dir, "rev-parse", "dev0") != testGit(t, f.remote, "rev-parse", "dev") ||
				testGit(t, f.dir, "rev-parse", "dev0^") != remoteBase {
				t.Fatal("应先同步并 rebase，再快进合入本地开发分支并推送")
			}
			if testGit(t, f.dir, "rev-list", "--merges", remoteBase+"..dev0") != "" {
				t.Fatal("完成操作不应产生合并提交")
			}
			exists := testGit(t, f.dir, "branch", "--list", "feat/login") != ""
			if exists == deleteBranch {
				t.Fatal("应按用户选择保留或删除本地功能分支")
			}
			if testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev\nrefs/heads/main" ||
				testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/tags/") != "" ||
				testGit(t, f.remote, "rev-parse", "main") != main {
				t.Fatal("只能推送远端 dev，不能修改 main 或发布标签、功能分支")
			}
		})
	}
}

func TestLocalFeatureFinishPushFailureKeepsFeatureAndCanRetry(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	remote := testGit(t, f.remote, "rev-parse", "dev")
	hook := writeTestHook(t, f.remote, "pre-receive", "exit 1")
	workflow := testLocalFeature(f.dir, LocalFeatureConfig{})
	result, err := workflow.Finish(context.Background(), FinishInput{DeleteBranch: true})
	if err == nil || !slices.Equal(result.IntegratedInto, []string{"dev"}) || len(result.Pushes) != 1 || result.Pushes[0].Pushed || result.BranchDeleted {
		t.Fatalf("推送失败应返回已合入但未推送的结果: %+v, %v", result, err)
	}
	if testGit(t, f.dir, "rev-parse", "feat/login") != feature || testGit(t, f.dir, "rev-parse", "dev") != feature ||
		testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("失败时应保留本地集成结果和功能分支，不改写远端")
	}
	if slices.Contains(result.CompletedSteps, "push") || slices.Contains(result.CompletedSteps, "delete_feature_branch") {
		t.Fatal("不能将失败或未执行的步骤报告为完成")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.dir, "switch", "feat/login")
	result, err = workflow.Finish(context.Background(), FinishInput{DeleteBranch: true})
	if err != nil || !result.Pushes[0].Pushed || !result.BranchDeleted || testGit(t, f.remote, "rev-parse", "dev") != feature {
		t.Fatalf("解除阻碍并回到功能分支后应可重试: %v", err)
	}
}

func TestLocalFeatureFinishDoesNotForcePushConcurrentRemoteUpdate(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	commitTestFile(t, f.seed, "concurrent.txt", "another developer\n")
	remote := testGit(t, f.seed, "rev-parse", "HEAD")
	// 在 Finish 完成 fetch 后、实际推送前，通过真实 Git hook 更新远端。
	writeTestHook(t, filepath.Join(f.dir, ".git"), "pre-push",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+shellQuoteTest(f.seed)+" push --no-verify origin dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{DeleteBranch: true})
	if err == nil || len(result.Pushes) != 1 || result.Pushes[0].Pushed || result.BranchDeleted {
		t.Fatalf("远端并发更新后应停止推送和删除: %+v, %v", result, err)
	}
	if testGit(t, f.remote, "rev-parse", "dev") != remote || testGit(t, f.dir, "branch", "--list", "feat/login") == "" {
		t.Fatal("不能强推覆盖其他开发者的提交，也不能删除本地功能分支")
	}
}

func TestLocalFeatureFinishPreservesRebaseConflict(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "README.md", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	commitTestFile(t, f.seed, "README.md", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	remote := testGit(t, f.seed, "rev-parse", "HEAD")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{DeleteBranch: true})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || len(result.IntegratedInto) != 0 || len(result.Pushes) != 0 || result.BranchDeleted {
		t.Fatalf("rebase 冲突后不能继续集成、推送或删除: %+v, %v", result, err)
	}
	if testGit(t, f.dir, "rev-parse", "feat/login") != feature || testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("应保留冲突前的功能分支和远端代码")
	}
	busy, err := NewClient(f.dir).OperationInProgress(context.Background())
	if err != nil || !busy {
		t.Fatal("应保留 rebase 现场供用户处理")
	}
}

func TestLocalFeatureFinishCleanupFailureReportsSuccessfulPush(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	testGit(t, f.dir, "switch", "-c", "future-work")
	commitTestFile(t, f.dir, "later.txt", "not integrated\n")
	future := testGit(t, f.dir, "rev-parse", "HEAD")
	testGit(t, f.dir, "switch", "feat/login")
	writeTestHook(t, f.remote, "post-receive",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+shellQuoteTest(f.dir)+" update-ref refs/heads/feat/login "+shellQuoteTest(future))
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{DeleteBranch: true})
	if !errors.Is(err, ErrBranchNotIntegrated) || !result.Pushes[0].Pushed || result.BranchDeleted {
		t.Fatalf("推送成功但无法清理时应返回准确的部分结果: %+v, %v", result, err)
	}
	if testGit(t, f.remote, "rev-parse", "dev") != feature || testGit(t, f.dir, "rev-parse", "feat/login") != future {
		t.Fatal("应保留已推送的开发成果及功能分支上后来产生的提交")
	}
}

func TestLocalFeatureFinishRejectsDirtyWorktree(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	if err := os.WriteFile(filepath.Join(f.dir, "unfinished.txt"), []byte("unfinished\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{DeleteBranch: true})
	if !errors.Is(err, ErrDirtyWorktree) || testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatalf("未提交修改时应在同步和集成前停止: %v", err)
	}
}

func TestLocalFeatureFinishCancellationAndNonRepository(t *testing.T) {
	workflow := testLocalFeature(t.TempDir(), LocalFeatureConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := workflow.Finish(ctx, FinishInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	if _, err := workflow.Finish(context.Background(), FinishInput{}); err == nil {
		t.Fatal("应拒绝非 Git 工作区")
	}
}
