package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocalFeatureSubmitSupportsContinuedDevelopment(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "branch", "main")
	testGit(t, f.dir, "push", "origin", "main")
	main := testGit(t, f.remote, "rev-parse", "main")
	testGit(t, f.dir, "branch", "dev0")
	testGit(t, f.dir, "switch", "-c", "feat/login", "dev0")
	commitTestFile(t, f.dir, "feature/one.txt", "first part\n")
	testGit(t, f.dir, "tag", "local-only")
	commitTestFile(t, f.seed, "remote.txt", "team update\n")
	testGit(t, f.seed, "push", "origin", "dev")
	remoteBase := testGit(t, f.remote, "rev-parse", "dev")
	workflow := testLocalFeature(filepath.Join(f.dir, "feature"), LocalFeatureConfig{LocalDevBranch: "dev0"})
	for _, stage := range []string{"first_submit", "no_new_commits", "next_submit"} {
		t.Run(stage, func(t *testing.T) {
			before := testGit(t, f.remote, "rev-parse", "dev")
			if stage == "next_submit" {
				commitTestFile(t, f.dir, "feature/two.txt", "next part\n")
			}
			result, err := workflow.Submit(context.Background(), SubmitInput{})
			if err != nil {
				t.Fatal(err)
			}
			if result.Type != TaskTypeFeature || result.Branch != "feat/login" || !slices.Equal(result.IntegratedInto, []string{"dev0"}) ||
				!slices.Equal(result.Pushes, []PushResult{{Remote: "origin", Branch: "dev", Pushed: true}}) ||
				!slices.Contains(result.CompletedSteps, "return_feature_branch") {
				t.Fatalf("应报告集成、推送和返回功能分支的结果: %+v", result)
			}
			head := testGit(t, f.dir, "rev-parse", "feat/login")
			if testGit(t, f.dir, "branch", "--show-current") != "feat/login" || testGit(t, f.dir, "rev-parse", "dev0") != head || testGit(t, f.remote, "rev-parse", "dev") != head {
				t.Fatal("应推送集成结果并返回功能分支继续开发")
			}
			if stage == "no_new_commits" && before != head {
				t.Fatal("重复 Submit 不应创建重复提交")
			}
			if testGit(t, f.dir, "rev-list", "--merges", remoteBase+"..dev0") != "" || testGit(t, f.remote, "rev-parse", "main") != main ||
				testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev\nrefs/heads/main" ||
				testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/tags/") != "" {
				t.Fatal("应保持线性历史，只推送 dev，不推送功能分支或 Tag，不修改 main")
			}
		})
	}
	if testGit(t, f.dir, "rev-list", "--count", remoteBase+"..dev0") != "2" {
		t.Fatal("两次开发成果应各集成一次")
	}
}

func TestLocalFeatureSubmitPushFailureCanRetry(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	remote := testGit(t, f.remote, "rev-parse", "dev")
	hook := writeTestHook(t, f.remote, "pre-receive", "exit 1")
	workflow := testLocalFeature(f.dir, LocalFeatureConfig{})
	result, err := workflow.Submit(context.Background(), SubmitInput{})
	if err == nil || !slices.Equal(result.IntegratedInto, []string{"dev"}) || len(result.Pushes) != 1 || result.Pushes[0].Pushed || slices.Contains(result.CompletedSteps, "return_feature_branch") {
		t.Fatalf("应报告已合入但推送失败，不报告已返回: %+v / %v", result, err)
	}
	if testGit(t, f.dir, "branch", "--show-current") != "dev" || testGit(t, f.dir, "rev-parse", "feat/login") != feature || testGit(t, f.dir, "rev-parse", "dev") != feature || testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("失败时应保留功能分支、本地集成结果及远端原提交")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.dir, "switch", "feat/login")
	result, err = workflow.Submit(context.Background(), SubmitInput{})
	if err != nil || !result.Pushes[0].Pushed || testGit(t, f.dir, "branch", "--show-current") != "feat/login" || testGit(t, f.remote, "rev-parse", "dev") != feature {
		t.Fatalf("回到功能分支后应可重试: %+v / %v", result, err)
	}
}

func TestLocalFeatureSubmitPreservesRebaseConflict(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "README.md", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	commitTestFile(t, f.seed, "README.md", "team update\n")
	testGit(t, f.seed, "push", "origin", "dev")
	remote := testGit(t, f.remote, "rev-parse", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Operation != "rebase" || !slices.Equal(conflict.Files, []string{"README.md"}) || len(result.IntegratedInto) != 0 || len(result.Pushes) != 0 || slices.Contains(result.CompletedSteps, "return_feature_branch") {
		t.Fatalf("应返回冲突明细，不继续集成、推送或切换分支: %+v / %v", result, err)
	}
	busy, err := NewClient(f.dir).OperationInProgress(context.Background())
	if err != nil || !busy || testGit(t, f.dir, "rev-parse", "feat/login") != feature || testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("应保留 rebase 现场及原功能分支和远端提交")
	}
}

func TestLocalFeatureSubmitRejectsInvalidState(t *testing.T) {
	for _, state := range []string{"dev", "dirty", "busy"} {
		t.Run(state, func(t *testing.T) {
			f := newStartFixture(t)
			wantErr := ErrUnsupportedTaskType
			switch state {
			case "dirty", "busy":
				testGit(t, f.dir, "switch", "-c", "feat/login")
				if state == "dirty" {
					if err := os.WriteFile(filepath.Join(f.dir, "unfinished.txt"), []byte("unfinished\n"), 0600); err != nil {
						t.Fatal(err)
					}
					wantErr = ErrDirtyWorktree
				} else {
					if err := os.Mkdir(filepath.Join(f.dir, ".git", "rebase-merge"), 0700); err != nil {
						t.Fatal(err)
					}
					wantErr = ErrOperationInProgress
				}
			}
			before := testGit(t, f.dir, "rev-parse", "origin/dev")
			commitTestFile(t, f.seed, "remote.txt", "new remote\n")
			testGit(t, f.seed, "push", "origin", "dev")
			_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{})
			if !errors.Is(err, wantErr) || testGit(t, f.dir, "rev-parse", "origin/dev") != before {
				t.Fatalf("不满足条件时应在 fetch 前停止: %v", err)
			}
		})
	}
}

func TestLocalFeatureSubmitReturnFailureReportsSuccessfulPush(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	feature := testGit(t, f.dir, "rev-parse", "HEAD")
	otherWorktree := filepath.Join(t.TempDir(), "other")
	writeTestHook(t, f.remote, "post-receive",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+shellQuoteTest(f.dir)+" worktree add "+shellQuoteTest(otherWorktree)+" feat/login")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{})
	if err == nil || len(result.Pushes) != 1 || !result.Pushes[0].Pushed || !slices.Contains(result.CompletedSteps, "push") || slices.Contains(result.CompletedSteps, "return_feature_branch") {
		t.Fatalf("推送成功但无法切回时应保留准确结果: %+v / %v", result, err)
	}
	if testGit(t, f.remote, "rev-parse", "dev") != feature || testGit(t, f.dir, "rev-parse", "feat/login") != feature || testGit(t, f.dir, "branch", "--show-current") != "dev" {
		t.Fatal("不能撤销已推送结果或删除功能分支")
	}
}

func TestLocalFeatureSubmitCancellationAndNonRepository(t *testing.T) {
	workflow := testLocalFeature(t.TempDir(), LocalFeatureConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := workflow.Submit(ctx, SubmitInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	if _, err := workflow.Submit(context.Background(), SubmitInput{}); err == nil {
		t.Fatal("应拒绝非 Git 工作区")
	}
}
