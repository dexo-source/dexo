package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocalFeatureSubmitCommitsSelectionAndRestoresChanges(t *testing.T) {
	f := newStartFixture(t)
	writeHotfixTestFile(t, f.dir, "older.txt", "existing stash\n")
	testGit(t, f.dir, "stash", "push", "-u", "-m", "user stash")
	older := testGit(t, f.dir, "rev-parse", "refs/stash")
	testGit(t, f.dir, "switch", "-c", "feat/login")
	writeHotfixTestFile(t, f.dir, "README.md", "remaining tracked change\n")
	writeHotfixTestFile(t, f.dir, "selected.txt", "selected change\n")
	writeHotfixTestFile(t, f.dir, "draft.txt", "remaining untracked change\n")
	commitTestFile(t, f.seed, "team.txt", "remote development\n")
	testGit(t, f.seed, "push", "origin", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{Message: "feat: partial progress", Files: []string{"selected.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.CommitID != testGit(t, f.dir, "rev-parse", "HEAD") || !result.ChangesRestored || result.StashID != "" || !slices.Contains(result.CompletedSteps, "restore_remaining_changes") || !result.Pushes[0].Pushed {
		t.Fatalf("应返回 rebase 后的提交，推送后恢复剩余修改: %+v", result)
	}
	if testGit(t, f.remote, "show", "dev:selected.txt") != "selected change" || testGit(t, f.remote, "show", "dev:README.md") != "initial" || testGit(t, f.remote, "ls-tree", "--name-only", "dev", "draft.txt") != "" {
		t.Fatal("只能集成并推送选中的修改")
	}
	for file, want := range map[string]string{"README.md": "remaining tracked change\n", "draft.txt": "remaining untracked change\n"} {
		if data, err := os.ReadFile(filepath.Join(f.dir, file)); err != nil || string(data) != want {
			t.Fatalf("应恢复未选中的修改 %q: %v", file, err)
		}
	}
	if testGit(t, f.dir, "branch", "--show-current") != "feat/login" || testGit(t, f.dir, "stash", "list", "--format=%H") != older || testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev" {
		t.Fatal("应返回功能分支，保留原有 stash，且只推送 dev")
	}
}

func TestLocalFeatureSubmitPreservesStashOnFailure(t *testing.T) {
	for _, failure := range []string{"push", "restore_conflict"} {
		t.Run(failure, func(t *testing.T) {
			f := newStartFixture(t)
			testGit(t, f.dir, "switch", "-c", "feat/login")
			writeHotfixTestFile(t, f.dir, "README.md", "remaining local change\n")
			writeHotfixTestFile(t, f.dir, "selected.txt", "selected change\n")
			if failure == "push" {
				writeTestHook(t, f.remote, "pre-receive", "exit 1")
			} else {
				commitTestFile(t, f.seed, "README.md", "conflicting remote change\n")
				testGit(t, f.seed, "push", "origin", "dev")
			}
			remote := testGit(t, f.remote, "rev-parse", "dev")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Submit(context.Background(), SubmitInput{Message: "feat: partial progress", Files: []string{"selected.txt"}})
			if err == nil || result.StashID == "" || result.CommitID == "" || result.ChangesRestored || testGit(t, f.dir, "stash", "list", "--format=%H") != result.StashID {
				t.Fatalf("失败时应保留提交及剩余修改的 stash: %+v / %v", result, err)
			}
			if failure == "push" {
				if result.Pushes[0].Pushed || testGit(t, f.remote, "rev-parse", "dev") != remote || testGit(t, f.dir, "branch", "--show-current") != "dev" {
					t.Fatal("推送失败应保留本地集成现场，不覆盖远端")
				}
			} else {
				var conflict *ConflictError
				if !errors.As(err, &conflict) || conflict.Operation != "stash apply" || !slices.Equal(conflict.Files, []string{"README.md"}) || !result.Pushes[0].Pushed || testGit(t, f.dir, "branch", "--show-current") != "feat/login" {
					t.Fatalf("恢复失败应报告已成功推送，并保留 stash 冲突: %+v / %v", result, err)
				}
			}
		})
	}
}
