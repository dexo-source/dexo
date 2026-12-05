package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func newPromoteFixture(t *testing.T) startFixture {
	t.Helper()
	f := newStartFixture(t)
	testGit(t, f.seed, "branch", "main")
	testGit(t, f.seed, "push", "origin", "main")
	commitTestFile(t, f.seed, "one.txt", "first feature\n")
	commitTestFile(t, f.seed, "two.txt", "second feature\n")
	testGit(t, f.seed, "push", "origin", "dev")
	return f
}

func TestLocalFeaturePromoteFastForwardsAndSupportsMappings(t *testing.T) {
	for _, custom := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "custom"}[custom], func(t *testing.T) {
			f := newPromoteFixture(t)
			mainBefore := testGit(t, f.remote, "rev-parse", "main")
			dev := testGit(t, f.remote, "rev-parse", "dev")
			cfg := LocalFeatureConfig{}
			remote, localMain, remoteMain, localDev := "origin", "main", "main", "dev"
			if custom {
				testGit(t, f.seed, "push", "origin", "main:stable", "dev:integration")
				testGit(t, f.dir, "remote", "rename", "origin", "team")
				cfg = LocalFeatureConfig{Remote: "team", LocalMainBranch: "trunk", RemoteMainBranch: "stable", LocalDevBranch: "develop", RemoteDevBranch: "integration"}
				remote, localMain, remoteMain, localDev = "team", "trunk", "stable", "develop"
			}
			testGit(t, f.dir, "switch", "-c", "feat/unfinished")
			commitTestFile(t, f.dir, "local-only/file.txt", "not submitted\n")
			feature := testGit(t, f.dir, "rev-parse", "HEAD")
			testGit(t, f.dir, "tag", "local-only")
			testGit(t, f.dir, "config", "remote."+remote+".mirror", "true")
			testGit(t, f.dir, "config", "remote."+remote+".push", "refs/heads/feat/unfinished:refs/heads/unwanted")
			testGit(t, f.dir, "config", "push.followTags", "true")
			w := testLocalFeature(filepath.Join(f.dir, "local-only"), cfg)
			result, err := w.Promote(context.Background())
			if err != nil || !result.Integrated || result.SourceBranch != localDev || result.TargetBranch != localMain ||
				!slices.Equal(result.Pushes, []PushResult{{Remote: remote, Branch: remoteMain, Pushed: true}}) {
				t.Fatalf("应快进并仅推送配置中的主干: %+v / %v", result, err)
			}
			if testGit(t, f.dir, "branch", "--show-current") != localMain || testGit(t, f.dir, "rev-parse", localMain) != dev || testGit(t, f.remote, "rev-parse", remoteMain) != dev || testGit(t, f.dir, "rev-parse", localDev) != dev {
				t.Fatal("应先同步开发分支，再快进主干并停留在主干")
			}
			if testGit(t, f.remote, "rev-list", "--merges", mainBefore+".."+remoteMain) != "" || testGit(t, f.remote, "rev-list", "--count", mainBefore+".."+remoteMain) != "2" || testGit(t, f.dir, "rev-parse", "feat/unfinished") != feature {
				t.Fatal("只能提升 dev 已有提交，不能引入功能分支或创建合并提交")
			}
			if testGit(t, f.remote, "rev-parse", "dev") != dev || testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/tags/") != "" || testGit(t, f.remote, "ls-tree", "--name-only", remoteMain, "local-only") != "" {
				t.Fatal("不能推送 dev、Tag 或尚未集成的本地功能")
			}
			wantHeads := "refs/heads/dev\nrefs/heads/main"
			if custom {
				wantHeads = "refs/heads/dev\nrefs/heads/integration\nrefs/heads/main\nrefs/heads/stable"
			}
			if testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != wantHeads {
				t.Fatal("不能跟随 mirror 或 push 配置推送功能分支及其他引用")
			}
			if !slices.Contains(w.Describe().Operations, OperationPromote) {
				t.Fatal("应将 Promote 声明为项目级能力")
			}
			again, err := testLocalFeature(f.dir, cfg).Promote(context.Background())
			if err != nil || !again.Pushes[0].Pushed || testGit(t, f.remote, "rev-parse", remoteMain) != dev {
				t.Fatalf("重复 Promote 不能生成额外提交: %+v / %v", again, err)
			}
		})
	}
}

func TestLocalFeaturePromoteAfterHotfixPreservesDevHistory(t *testing.T) {
	f := newHotfixFinishFixture(t)
	w := testLocalFeature(f.dir, LocalFeatureConfig{})
	if _, err := w.Finish(context.Background(), FinishInput{BaseTag: "v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	mainBefore := testGit(t, f.remote, "rev-parse", "main")
	dev := testGit(t, f.remote, "rev-parse", "dev")
	promoted := ""
	testGit(t, f.dir, "config", "merge.ff", "only")
	for i := 0; i < 2; i++ {
		result, err := w.Promote(context.Background())
		if err != nil || !result.Integrated || !result.Pushes[0].Pushed {
			t.Fatalf("应直接将 dev 合入 main，不重写分支历史: %+v / %v", result, err)
		}
		if testGit(t, f.dir, "branch", "--show-current") != "main" || testGit(t, f.dir, "rev-parse", "dev") != dev || testGit(t, f.remote, "rev-parse", "dev") != dev {
			t.Fatal("应停留 main，不得改写本地和远端 dev 历史")
		}
		main := testGit(t, f.remote, "rev-parse", "main")
		if i == 0 {
			promoted = main
		} else if main != promoted {
			t.Fatal("重复 Promote 不能生成重复合并提交")
		}
	}
	if testGit(t, f.remote, "rev-list", "--count", "--merges", mainBefore+"..main") != "1" || testGit(t, f.remote, "rev-parse", "main^1") != mainBefore || testGit(t, f.remote, "rev-parse", "main^2") != dev {
		t.Fatal("分叉时应创建一个普通合并提交，保留 main、dev 的原始提交")
	}
	for _, file := range []string{"main-only.txt", "dev-only.txt", hotfixTestFile} {
		if testGit(t, f.remote, "ls-tree", "--name-only", "-z", "main", file) != file+"\x00" {
			t.Fatalf("主干应保留并包含 %q", file)
		}
	}
}

func TestLocalFeaturePromotePreservesMergeConflictAndSupportsContinue(t *testing.T) {
	f := newPromoteFixture(t)
	testGit(t, f.seed, "switch", "main")
	commitTestFile(t, f.seed, "README.md", "main change\n")
	testGit(t, f.seed, "switch", "dev")
	commitTestFile(t, f.seed, "README.md", "dev change\n")
	testGit(t, f.seed, "push", "origin", "main", "dev")
	remote := testGit(t, f.remote, "show-ref")
	main, dev := testGit(t, f.remote, "rev-parse", "main"), testGit(t, f.remote, "rev-parse", "dev")
	w := testLocalFeature(f.dir, LocalFeatureConfig{})
	result, err := w.Promote(context.Background())
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Operation != "merge" || !slices.Equal(conflict.Files, []string{"README.md"}) || result.Integrated || len(result.Pushes) != 0 {
		t.Fatalf("应保留 main 上的 merge 冲突，停止推送: %+v / %v", result, err)
	}
	busy, err := NewClient(f.dir).OperationInProgress(context.Background())
	if err != nil || !busy || testGit(t, f.dir, "rev-parse", "main") != main || testGit(t, f.dir, "rev-parse", "dev") != dev || testGit(t, f.remote, "show-ref") != remote || testGit(t, f.dir, "branch", "--show-current") != "main" {
		t.Fatal("不能重写 main/dev 或更新远端，应保留标准 merge 现场")
	}
	if _, err := w.Promote(context.Background()); !errors.Is(err, ErrOperationInProgress) {
		t.Fatalf("冲突未处理时应拒绝重新执行: %v", err)
	}
	writeHotfixTestFile(t, f.dir, "README.md", "resolved\n")
	testGit(t, f.dir, "add", "README.md")
	testGit(t, f.dir, "-c", "core.editor=true", "merge", "--continue")
	resolved := testGit(t, f.dir, "rev-parse", "main")
	if _, err := w.Promote(context.Background()); err != nil || testGit(t, f.remote, "rev-parse", "main") != resolved {
		t.Fatalf("使用原生 Git 解决冲突后应可重试，不再创建合并提交: %v", err)
	}
}

func TestLocalFeaturePromotePushFailureKeepsIntegration(t *testing.T) {
	for _, diverged := range []bool{false, true} {
		t.Run(map[bool]string{false: "fast_forward", true: "merged"}[diverged], func(t *testing.T) {
			f := newPromoteFixture(t)
			if diverged {
				testGit(t, f.seed, "switch", "main")
				commitTestFile(t, f.seed, "main-only.txt", "main only\n")
				testGit(t, f.seed, "push", "origin", "main")
			}
			remote := testGit(t, f.remote, "show-ref")
			hook := writeTestHook(t, f.remote, "pre-receive", "exit 1")
			w := testLocalFeature(f.dir, LocalFeatureConfig{})
			result, err := w.Promote(context.Background())
			if err == nil || !result.Integrated || !slices.Equal(result.Pushes, []PushResult{{Remote: "origin", Branch: "main"}}) || testGit(t, f.remote, "show-ref") != remote {
				t.Fatalf("应报告已本地集成但推送失败，保留现场: %+v / %v", result, err)
			}
			local := testGit(t, f.dir, "rev-parse", "main")
			if err := os.Remove(hook); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Promote(context.Background()); err != nil || testGit(t, f.remote, "rev-parse", "main") != local {
				t.Fatalf("重试应推送保留的本地结果，不重复提交: %v", err)
			}
		})
	}
}

func TestLocalFeaturePromoteDoesNotForcePushConcurrentUpdate(t *testing.T) {
	f := newPromoteFixture(t)
	testGit(t, f.seed, "switch", "main")
	commitTestFile(t, f.seed, "concurrent.txt", "another developer\n")
	remoteTip := testGit(t, f.seed, "rev-parse", "HEAD")
	writeTestHook(t, filepath.Join(f.dir, ".git"), "pre-push",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+shellQuoteTest(f.seed)+" push --no-verify origin main")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Promote(context.Background())
	if err == nil || !result.Integrated || len(result.Pushes) != 1 || result.Pushes[0].Pushed || testGit(t, f.remote, "rev-parse", "main") != remoteTip {
		t.Fatalf("远端并发更新后不能强推覆盖，应保留本地集成结果: %+v / %v", result, err)
	}
}

func TestLocalFeaturePromoteRejectsInvalidState(t *testing.T) {
	for _, state := range []string{"dirty", "busy", "detached", "same_local", "same_remote", "invalid_branch", "canceled"} {
		t.Run(state, func(t *testing.T) {
			f := newPromoteFixture(t)
			cfg := LocalFeatureConfig{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var wantErr error
			switch state {
			case "dirty":
				writeHotfixTestFile(t, f.dir, "unfinished.txt", "unfinished\n")
				wantErr = ErrDirtyWorktree
			case "busy":
				if err := os.Mkdir(filepath.Join(f.dir, ".git", "rebase-merge"), 0700); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrOperationInProgress
			case "detached":
				testGit(t, f.dir, "switch", "--detach")
				wantErr = ErrDetachedHEAD
			case "same_local":
				cfg.LocalMainBranch = "dev"
			case "same_remote":
				cfg.RemoteMainBranch = "dev"
			case "invalid_branch":
				cfg.LocalMainBranch = "bad name"
			case "canceled":
				cancel()
				wantErr = context.Canceled
			}
			before := testGit(t, f.dir, "show-ref")
			result, err := testLocalFeature(f.dir, cfg).Promote(ctx)
			if err == nil || (wantErr != nil && !errors.Is(err, wantErr)) || (result != nil && (result.Integrated || len(result.Pushes) != 0)) || testGit(t, f.dir, "show-ref") != before {
				t.Fatalf("应在 fetch 和分支更新前拒绝无效状态: %+v / %v", result, err)
			}
		})
	}
	if _, err := testLocalFeature(t.TempDir(), LocalFeatureConfig{}).Promote(context.Background()); err == nil {
		t.Fatal("不能在非 Git 仓库中执行 Promote")
	}
}

func TestLocalFeaturePromotePreservesExistingDevMergeCommits(t *testing.T) {
	f := newPromoteFixture(t)
	testGit(t, f.seed, "switch", "-c", "side")
	commitTestFile(t, f.seed, "side.txt", "side feature\n")
	testGit(t, f.seed, "switch", "dev")
	testGit(t, f.seed, "merge", "--no-ff", "--no-edit", "side")
	testGit(t, f.seed, "push", "origin", "dev")
	dev := testGit(t, f.remote, "rev-parse", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Promote(context.Background())
	if err != nil || !result.Integrated || !result.Pushes[0].Pushed || testGit(t, f.remote, "rev-parse", "main") != dev || testGit(t, f.dir, "rev-parse", "dev") != dev {
		t.Fatalf("应保留 dev 已有合并历史，不要求用户整理或重写提交: %+v / %v", result, err)
	}
}
