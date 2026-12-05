package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocalFeatureHotfixStartFromLatestRemoteTag(t *testing.T) {
	for _, annotated := range []bool{false, true} {
		t.Run(map[bool]string{false: "lightweight", true: "annotated"}[annotated], func(t *testing.T) {
			f := newStartFixture(t)
			testGit(t, f.seed, "tag", "v1.9.0")
			commitTestFile(t, f.seed, "release.txt", "released\n")
			want := testGit(t, f.seed, "rev-parse", "HEAD")
			if annotated {
				testGit(t, f.seed, "tag", "-a", "v1.10.0", "-m", "release")
			} else {
				testGit(t, f.seed, "tag", "v1.10.0")
			}
			testGit(t, f.seed, "push", "origin", "--tags")
			// 较低版本在更晚的提交上创建，也不应优先于 v1.10.0。
			commitTestFile(t, f.seed, "newer.txt", "unreleased\n")
			testGit(t, f.seed, "tag", "v1.8.0")
			testGit(t, f.seed, "push", "origin", "dev", "--tags")
			testGit(t, f.dir, "tag", "v99.0.0") // 本地未发布 Tag 不参与选择。
			testGit(t, f.dir, "branch", "main")
			testGit(t, f.dir, "switch", "-c", "feat/previous")
			commitTestFile(t, f.dir, "临时目录/file.txt", "feature\n")
			before := testGit(t, f.dir, "rev-parse", "dev", "main", "feat/previous")
			remoteBefore := testGit(t, f.remote, "show-ref")
			testGit(t, f.dir, "config", "branch.autoSetupMerge", "always")
			testGit(t, f.dir, "remote", "rename", "origin", "team")
			workflow := testLocalFeature(filepath.Join(f.dir, "临时目录"), LocalFeatureConfig{Remote: "team"})
			result, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeHotfix, Name: " login "})
			if err != nil {
				t.Fatal(err)
			}
			if result.Type != TaskTypeHotfix || result.Branch != "hotfix/login" || result.BaseTag != "v1.10.0" || result.BaseBranch != "" {
				t.Fatalf("修复创建结果不符: %+v", result)
			}
			if testGit(t, f.dir, "branch", "--show-current") != result.Branch || testGit(t, f.dir, "rev-parse", "HEAD") != want {
				t.Fatal("应切换到基于最新远端 Tag 的修复分支")
			}
			if testGit(t, f.dir, "for-each-ref", "--format=%(upstream)", "refs/heads/hotfix/login") != "" {
				t.Fatal("修复分支不应配置上游")
			}
			if testGit(t, f.remote, "show-ref") != remoteBefore {
				t.Fatal("Start 不应更改远端分支或 Tag")
			}
			if testGit(t, f.dir, "rev-parse", "dev", "main", "feat/previous") != before {
				t.Fatal("不应改变已有 main、dev 或功能分支")
			}
		})
	}
}

func TestLocalFeatureHotfixStartFailuresPreserveBranch(t *testing.T) {
	for _, state := range []string{"no_tags", "missing_remote", "dirty", "existing", "busy", "tag_conflict", "invalid_tag_target"} {
		t.Run(state, func(t *testing.T) {
			f := newStartFixture(t)
			config := LocalFeatureConfig{}
			var wantErr error
			switch state {
			case "no_tags":
				testGit(t, f.dir, "tag", "v99.0.0")
				wantErr = ErrNoTags
			case "missing_remote":
				config.Remote = "missing"
			case "dirty":
				if err := os.WriteFile(filepath.Join(f.dir, "README.md"), []byte("unfinished\n"), 0600); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrDirtyWorktree
			case "existing":
				testGit(t, f.dir, "branch", "hotfix/login")
				wantErr = ErrBranchExists
			case "busy":
				if err := os.WriteFile(filepath.Join(f.dir, ".git", "CHERRY_PICK_HEAD"), []byte(testGit(t, f.dir, "rev-parse", "HEAD")+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrOperationInProgress
			case "tag_conflict":
				testGit(t, f.dir, "tag", "v1.0.0")
				commitTestFile(t, f.seed, "release.txt", "release\n")
				testGit(t, f.seed, "tag", "v1.0.0")
				testGit(t, f.seed, "push", "origin", "--tags")
			case "invalid_tag_target":
				blob := testGit(t, f.seed, "rev-parse", "HEAD:README.md")
				testGit(t, f.seed, "tag", "v1.0.0", blob)
				testGit(t, f.seed, "push", "origin", "--tags")
			}
			before := testGit(t, f.dir, "show-ref")
			result, err := testLocalFeature(f.dir, config).Start(context.Background(), StartInput{Type: TaskTypeHotfix, Name: "login"})
			if err == nil || (wantErr != nil && !errors.Is(err, wantErr)) {
				t.Fatalf("预期失败 %v，实际 %v", wantErr, err)
			}
			if result == nil || slices.Contains(result.CompletedSteps, "create_branch") {
				t.Fatalf("应返回失败前完成的步骤: %+v", result)
			}
			if testGit(t, f.dir, "branch", "--show-current") != "dev" {
				t.Fatal("失败不应切换分支")
			}
			if state != "invalid_tag_target" && testGit(t, f.dir, "show-ref") != before {
				t.Fatal("失败不应改变已有引用")
			}
		})
	}
}

func TestLocalFeatureHotfixStartValidation(t *testing.T) {
	f := newStartFixture(t)
	w := testLocalFeature(f.dir, LocalFeatureConfig{})
	for _, name := range []string{" ", "bad name", "fix..login"} {
		if result, err := w.Start(context.Background(), StartInput{Type: TaskTypeHotfix, Name: name}); err == nil || result != nil {
			t.Fatalf("应拒绝名称 %q: %+v, %v", name, result, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Start(ctx, StartInput{Type: TaskTypeHotfix, Name: "login"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	if _, err := testLocalFeature(t.TempDir(), LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeHotfix, Name: "login"}); err == nil {
		t.Fatal("应拒绝非 Git 仓库")
	}
	for _, task := range w.Describe().TaskTypes {
		if task.Type == TaskTypeHotfix {
			if !slices.Equal(task.Operations, []WorkflowOperation{OperationStart, OperationSubmit, OperationFinish}) || task.CanDeleteOnFinish {
				t.Fatalf("hotfix 应支持 Start、Submit 和 Finish，但不在 Finish 时删除分支: %+v", task)
			}
			return
		}
	}
	t.Fatal("应声明 hotfix Start 能力")
}
