package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLocalFeatureSyncRebasesFeatureOntoUpdatedBase(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "branch", "dev0", "dev")
	testGit(t, f.dir, "switch", "-c", "feat/login", "dev0")
	commitTestFile(t, f.dir, "功能目录/one.txt", "feature one\n")
	commitTestFile(t, f.dir, "two.txt", "feature two\n")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	testGit(t, f.dir, "branch", "feat/backup")
	testGit(t, f.dir, "config", "rebase.updateRefs", "true")
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	remote := testGit(t, f.seed, "rev-parse", "HEAD")
	workflow := testLocalFeature(filepath.Join(f.dir, "功能目录"), LocalFeatureConfig{LocalDevBranch: "dev0"})
	result, err := workflow.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Type != TaskTypeFeature || result.Branch != "feat/login" || result.BaseBranch != "dev0" || !result.Changed {
		t.Fatalf("同步结果不符: %+v", result)
	}
	if testGit(t, f.dir, "branch", "--show-current") != "feat/login" || testGit(t, f.dir, "rev-parse", "dev0") != remote {
		t.Fatal("应更新开发分支并回到原功能分支")
	}
	testGit(t, f.dir, "merge-base", "--is-ancestor", "dev0", "feat/login")
	if testGit(t, f.dir, "rev-list", "--count", "dev0..feat/login") != "2" ||
		testGit(t, f.dir, "rev-list", "--merges", "dev0..feat/login") != "" || testGit(t, f.dir, "rev-parse", "HEAD") == before {
		t.Fatal("应在线性的开发分支基础上重放功能提交")
	}
	if testGit(t, f.dir, "rev-parse", "feat/backup") != before {
		t.Fatal("即使开启 rebase.updateRefs，也不能改写其他本地分支")
	}
	for _, name := range []string{"功能目录/one.txt", "two.txt", "remote.txt"} {
		if _, err := os.Stat(filepath.Join(f.dir, name)); err != nil {
			t.Fatalf("同步后应保留功能和远端文件 %q: %v", name, err)
		}
	}
	if testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev" ||
		testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("Sync 不应推送任何分支")
	}
}

func TestLocalFeatureSyncWithoutUpdates(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Changed || testGit(t, f.dir, "rev-parse", "HEAD") != before ||
		testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatal("没有更新时不应改写提交")
	}
}

func TestLocalFeatureSyncReportsBaseOnlyChange(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	testGit(t, f.dir, "fetch", "origin")
	testGit(t, f.dir, "rebase", "origin/dev")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || testGit(t, f.dir, "rev-parse", "HEAD") != before ||
		testGit(t, f.dir, "rev-parse", "dev") != testGit(t, f.seed, "rev-parse", "HEAD") {
		t.Fatal("仅开发分支更新时，也应报告本地分支发生变化")
	}
}

func TestLocalFeatureSyncUsesAheadLocalBase(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	testGit(t, f.dir, "switch", "dev")
	commitTestFile(t, f.dir, "local.txt", "local base\n")
	base := testGit(t, f.dir, "rev-parse", "dev")
	testGit(t, f.dir, "switch", "feat/login")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || testGit(t, f.dir, "rev-parse", "HEAD^") != base || testGit(t, f.dir, "rev-parse", "dev") != base {
		t.Fatal("应保留领先远端的本地开发提交，并将功能提交 rebase 到其上")
	}
}

func TestLocalFeatureSyncCreatesMissingLocalBase(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{LocalDevBranch: "dev0"}).Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || testGit(t, f.dir, "rev-parse", "dev0") != testGit(t, f.remote, "rev-parse", "dev") ||
		testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatal("应建立缺失的本地开发分支，并回到功能分支")
	}
}

func TestLocalFeatureSyncPreservesConflictAndSupportsNativeContinue(t *testing.T) {
	f := newStartFixture(t)
	name := "冲突 文件.txt"
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, name, "feature\n")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	commitTestFile(t, f.seed, name, "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	workflow := testLocalFeature(f.dir, LocalFeatureConfig{})
	result, err := workflow.Sync(context.Background())
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Operation != "rebase" || !slices.Equal(conflict.Files, []string{name}) {
		t.Fatalf("应返回原始冲突文件路径: %v", err)
	}
	if !result.Changed || !slices.Contains(result.CompletedSteps, "sync_base_branch") || slices.Contains(result.CompletedSteps, "rebase") {
		t.Fatalf("应准确返回冲突前完成的同步步骤: %+v", result)
	}
	if testGit(t, f.dir, "rev-parse", "feat/login") != before {
		t.Fatal("冲突时不应覆盖原功能分支引用")
	}
	content, readErr := os.ReadFile(filepath.Join(f.dir, name))
	if readErr != nil || !strings.Contains(string(content), "<<<<<<<") {
		t.Fatal("应保留冲突标记供编辑器处理")
	}
	if _, err := workflow.Sync(context.Background()); !errors.Is(err, ErrOperationInProgress) {
		t.Fatalf("rebase 未完成时应停止再次同步: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte("resolved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.dir, "add", "--", name)
	testGit(t, f.dir, "-c", "core.editor=true", "rebase", "--continue")
	result, err = workflow.Sync(context.Background())
	if err != nil || result.Changed || testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatalf("使用原生 Git 解决冲突后应可正常再次同步: %v", err)
	}
}

func TestLocalFeatureSyncRejectsDivergedBase(t *testing.T) {
	f := newStartFixture(t)
	commitTestFile(t, f.dir, "local.txt", "local\n")
	base := testGit(t, f.dir, "rev-parse", "dev")
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Sync(context.Background())
	if !errors.Is(err, ErrBranchDiverged) || !slices.Contains(result.CompletedSteps, "fetch") || result.Changed {
		t.Fatalf("开发分支分叉时应停止: %v", err)
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != before || testGit(t, f.dir, "rev-parse", "dev") != base ||
		testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatal("不应重写分叉分支或切离功能分支")
	}
}

func TestLocalFeatureSyncRejectsInvalidStateBeforeFetch(t *testing.T) {
	for _, state := range []string{"dev", "hotfix", "detached", "dirty"} {
		t.Run(state, func(t *testing.T) {
			f := newStartFixture(t)
			wantErr := ErrUnsupportedTaskType
			switch state {
			case "hotfix":
				testGit(t, f.dir, "switch", "-c", "hotfix/fix")
			case "detached":
				testGit(t, f.dir, "switch", "--detach")
				wantErr = ErrDetachedHEAD
			case "dirty":
				testGit(t, f.dir, "switch", "-c", "feat/login")
				if err := os.WriteFile(filepath.Join(f.dir, "unfinished.txt"), []byte("unfinished\n"), 0600); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrDirtyWorktree
			}
			remoteBefore := testGit(t, f.dir, "rev-parse", "origin/dev")
			commitTestFile(t, f.seed, "remote.txt", "remote\n")
			testGit(t, f.seed, "push", "origin", "dev")
			_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Sync(context.Background())
			if !errors.Is(err, wantErr) || testGit(t, f.dir, "rev-parse", "origin/dev") != remoteBefore {
				t.Fatalf("不满足前置条件时应在 fetch 前停止: %v", err)
			}
		})
	}
}

func TestLocalFeatureSyncFetchFailurePreservesBranches(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/login")
	commitTestFile(t, f.dir, "feature.txt", "feature\n")
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	base := testGit(t, f.dir, "rev-parse", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{Remote: "missing"}).Sync(context.Background())
	if err == nil || result.Changed || slices.Contains(result.CompletedSteps, "fetch") {
		t.Fatal("fetch 失败应返回未完成同步的结果")
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != before || testGit(t, f.dir, "rev-parse", "dev") != base ||
		testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
		t.Fatal("fetch 失败后不应修改本地分支")
	}
}

func TestLocalFeatureSyncCancellationAndNonRepository(t *testing.T) {
	workflow := testLocalFeature(t.TempDir(), LocalFeatureConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := workflow.Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	if _, err := workflow.Sync(context.Background()); err == nil {
		t.Fatal("应拒绝非 Git 工作区")
	}
}
