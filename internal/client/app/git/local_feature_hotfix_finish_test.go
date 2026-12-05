package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const hotfixTestFile = "修复 文件.txt"

func newHotfixFinishFixture(t *testing.T) startFixture {
	t.Helper()
	f := newStartFixture(t)
	testGit(t, f.seed, "tag", "v1.0.0")
	testGit(t, f.seed, "switch", "-c", "main")
	commitTestFile(t, f.seed, "main-only.txt", "not released\n")
	testGit(t, f.seed, "push", "origin", "main", "--tags")
	testGit(t, f.seed, "switch", "dev")
	commitTestFile(t, f.seed, "dev-only.txt", "new feature\n")
	testGit(t, f.seed, "push", "origin", "dev")
	if _, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeHotfix, Name: "login"}); err != nil {
		t.Fatal(err)
	}
	commitTestFile(t, f.dir, hotfixTestFile, "first fix\n")
	commitTestFile(t, f.dir, hotfixTestFile, "second fix\n")
	return f
}

func TestLocalFeatureHotfixFinishPushesAndKeepsBranches(t *testing.T) {
	for _, deleteRequested := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "delete_flag_ignored"}[deleteRequested], func(t *testing.T) {
			f := newHotfixFinishFixture(t)
			source := testGit(t, f.dir, "rev-parse", "HEAD")
			mainBefore := testGit(t, f.remote, "rev-parse", "main")
			devBefore := testGit(t, f.remote, "rev-parse", "dev")
			// 模拟发布后，新 Tag 已经指向修复分支末尾；Finish 仍使用原始起点。
			testGit(t, f.dir, "tag", "v1.0.1")
			testGit(t, f.dir, "push", "origin", "v1.0.1")
			remoteTags := testGit(t, f.remote, "show-ref", "--tags")
			testGit(t, f.dir, "tag", "-a", "local-only", "-m", "do not publish")
			testGit(t, f.dir, "config", "remote.origin.mirror", "true")
			testGit(t, f.dir, "config", "push.followTags", "true")
			testGit(t, f.dir, "config", "remote.origin.push", "refs/heads/hotfix/login:refs/heads/unwanted")
			// 首次推送前，两侧本地集成都必须完成；main 推送前远端 dev 必须已有修复。
			writeTestHook(t, f.remote, "pre-receive",
				"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
					"git -C "+shellQuoteTest(f.dir)+" cat-file -e "+shellQuoteTest("main:"+hotfixTestFile)+" || exit 1\n"+
					"git -C "+shellQuoteTest(f.dir)+" cat-file -e "+shellQuoteTest("dev:"+hotfixTestFile)+" || exit 1\n"+
					"while read old new ref; do\n"+
					"case \"$ref\" in refs/heads/main|refs/heads/dev) git -C "+shellQuoteTest(f.remote)+" show-ref --verify --quiet refs/heads/hotfix/login || exit 1 ;; esac\n"+
					"if [ \"$ref\" = refs/heads/main ]; then git -C "+shellQuoteTest(f.remote)+" cat-file -e "+shellQuoteTest("dev:"+hotfixTestFile)+" || exit 1; fi\ndone")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0", DeleteBranch: deleteRequested})
			if err != nil {
				t.Fatal(err)
			}
			if result.Type != TaskTypeHotfix || result.Branch != "hotfix/login" || !slices.Equal(result.IntegratedInto, []string{"main", "dev"}) || result.BranchDeleted {
				t.Fatalf("结果不符: %+v", result)
			}
			if !slices.Equal(result.Pushes, []PushResult{
				{Remote: "origin", Branch: "hotfix/login", Pushed: true},
				{Remote: "origin", Branch: "dev", Pushed: true},
				{Remote: "origin", Branch: "main", Pushed: true},
			}) {
				t.Fatalf("推送结果不符: %+v", result.Pushes)
			}
			for branch, before := range map[string]string{"main": mainBefore, "dev": devBefore} {
				if testGit(t, f.remote, "show", branch+":"+hotfixTestFile) != "second fix" ||
					testGit(t, f.remote, "rev-list", "--count", before+".."+branch) != "2" ||
					testGit(t, f.remote, "rev-list", "--merges", before+".."+branch) != "" {
					t.Fatal("两个分支都应按顺序获得两条修复提交，并保持线性历史")
				}
				if testGit(t, f.dir, "rev-parse", branch) != testGit(t, f.remote, "rev-parse", branch) {
					t.Fatal("本地目标分支应与推送后的远端一致")
				}
			}
			if testGit(t, f.remote, "ls-tree", "--name-only", "main", "dev-only.txt") != "" ||
				testGit(t, f.remote, "ls-tree", "--name-only", "dev", "main-only.txt") != "" {
				t.Fatal("不能将 main 和 dev 各自的新功能互相带入")
			}
			if testGit(t, f.remote, "show-ref", "--tags") != remoteTags ||
				testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev\nrefs/heads/hotfix/login\nrefs/heads/main" {
				t.Fatal("只能推送 hotfix、main、dev，不能发布新 Tag 或其他分支")
			}
			if testGit(t, f.dir, "rev-parse", "hotfix/login") != source || testGit(t, f.remote, "rev-parse", "hotfix/login") != source {
				t.Fatal("必须保留本地和远端修复分支的原始提交")
			}
			if testGit(t, f.dir, "branch", "--show-current") != "hotfix/login" || !slices.Contains(result.CompletedSteps, "return_hotfix_branch") {
				t.Fatal("成功后应返回修复分支并记录完成步骤")
			}
		})
	}
}

func TestLocalFeatureHotfixFinishReturnFailureKeepsSuccessfulPushes(t *testing.T) {
	f := newHotfixFinishFixture(t)
	source := testGit(t, f.dir, "rev-parse", "hotfix/login")
	otherWorktree := filepath.Join(t.TempDir(), "other")
	writeTestHook(t, f.remote, "post-receive",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"while read old new ref; do\nif [ \"$ref\" = refs/heads/main ]; then\n"+
			"git -C "+shellQuoteTest(f.dir)+" worktree add "+shellQuoteTest(otherWorktree)+" hotfix/login\nfi\ndone")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0"})
	if err == nil || !slices.Equal(result.Pushes, []PushResult{
		{Remote: "origin", Branch: "hotfix/login", Pushed: true},
		{Remote: "origin", Branch: "dev", Pushed: true},
		{Remote: "origin", Branch: "main", Pushed: true},
	}) || slices.Contains(result.CompletedSteps, "return_hotfix_branch") {
		t.Fatalf("全部推送成功但无法切回时，不能误报返回成功或推送失败: %+v / %v", result, err)
	}
	if testGit(t, f.dir, "rev-parse", "hotfix/login") != source || testGit(t, f.remote, "rev-parse", "hotfix/login") != source || result.BranchDeleted {
		t.Fatal("不能撤销已推送结果或删除修复分支")
	}
}

func TestLocalFeatureHotfixFinishCanRetryAfterDevPushFails(t *testing.T) {
	f := newHotfixFinishFixture(t)
	before := testGit(t, f.remote, "rev-parse", "dev")
	mainBefore := testGit(t, f.remote, "rev-parse", "main")
	hook := writeTestHook(t, f.remote, "pre-receive", "while read old new ref; do\n  if [ \"$ref\" = refs/heads/dev ]; then exit 1; fi\ndone")
	w := testLocalFeature(f.dir, LocalFeatureConfig{})
	input := FinishInput{BaseTag: "v1.0.0", DeleteBranch: true}
	result, err := w.Finish(context.Background(), input)
	if err == nil || len(result.Pushes) != 2 || !result.Pushes[0].Pushed || result.Pushes[1].Pushed || result.BranchDeleted ||
		!slices.Equal(result.IntegratedInto, []string{"main", "dev"}) {
		t.Fatalf("应报告仅 hotfix 已推送，main、dev 已本地集成: %+v, %v", result, err)
	}
	main := testGit(t, f.dir, "rev-parse", "main")
	dev := testGit(t, f.dir, "rev-parse", "dev")
	if testGit(t, f.remote, "rev-parse", "dev") != before || testGit(t, f.remote, "rev-parse", "main") != mainBefore || testGit(t, f.dir, "branch", "--list", "hotfix/login") == "" {
		t.Fatal("dev 推送失败必须保留修复分支和远端原状")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.dir, "switch", "hotfix/login")
	result, err = w.Finish(context.Background(), input)
	if err != nil || result.BranchDeleted || len(result.Pushes) != 3 || !result.Pushes[2].Pushed {
		t.Fatalf("解除阻碍并回到 hotfix 后应可以重试: %+v, %v", result, err)
	}
	if testGit(t, f.remote, "rev-parse", "main") != main || testGit(t, f.remote, "rev-parse", "dev") != dev {
		t.Fatal("重试不能重复应用已经存在的修复提交")
	}
}

func TestLocalFeatureHotfixFinishPreservesCherryPickConflict(t *testing.T) {
	for _, target := range []string{"main", "dev"} {
		t.Run(target, func(t *testing.T) {
			f := newHotfixFinishFixture(t)
			testGit(t, f.seed, "switch", target)
			commitTestFile(t, f.seed, hotfixTestFile, "conflicting change\n")
			testGit(t, f.seed, "push", "origin", target)
			before := testGit(t, f.remote, "show-ref")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0", DeleteBranch: true})
			var conflict *ConflictError
			if !errors.As(err, &conflict) || conflict.Operation != "cherry-pick" || !slices.Equal(conflict.Files, []string{hotfixTestFile}) || result.BranchDeleted {
				t.Fatalf("应返回实际冲突文件: %+v, %v", result, err)
			}
			if target == "main" && len(result.IntegratedInto) != 0 {
				t.Fatal("main 冲突时不能继续处理 dev")
			}
			if target == "dev" && !slices.Equal(result.IntegratedInto, []string{"main"}) {
				t.Fatalf("dev 冲突时应保留 main 已完成的本地集成: %+v", result)
			}
			busy, checkErr := NewClient(f.dir).OperationInProgress(context.Background())
			if checkErr != nil || !busy || testGit(t, f.dir, "branch", "--show-current") != target || testGit(t, f.remote, "show-ref") != before || len(result.Pushes) != 0 {
				t.Fatal("应保留 cherry-pick 现场，不推送任何分支")
			}
			if _, retryErr := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0"}); !errors.Is(retryErr, ErrOperationInProgress) {
				t.Fatalf("未完成原生操作时必须停止: %v", retryErr)
			}
		})
	}
}

func TestLocalFeatureHotfixFinishSupportsBranchMappings(t *testing.T) {
	f := newHotfixFinishFixture(t)
	testGit(t, f.seed, "push", "origin", "main:stable", "dev:integration")
	config := LocalFeatureConfig{LocalMainBranch: "trunk", RemoteMainBranch: "stable", LocalDevBranch: "develop", RemoteDevBranch: "integration"}
	result, err := testLocalFeature(f.dir, config).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0", DeleteBranch: true})
	if err != nil || !slices.Equal(result.IntegratedInto, []string{"trunk", "develop"}) || len(result.Pushes) != 3 || result.Pushes[0].Branch != "hotfix/login" || result.Pushes[1].Branch != "integration" || result.Pushes[2].Branch != "stable" {
		t.Fatalf("应支持本地与远端分支映射: %+v, %v", result, err)
	}
	for _, branch := range []string{"stable", "integration"} {
		if testGit(t, f.remote, "show", branch+":"+hotfixTestFile) != "second fix" {
			t.Fatal("修复应推送到配置的远端分支")
		}
	}
}

func TestLocalFeatureHotfixFinishRejectsInvalidRange(t *testing.T) {
	for _, state := range []string{"missing_base", "bad_base", "nonancestor", "no_commits", "merge", "dirty"} {
		t.Run(state, func(t *testing.T) {
			f := newHotfixFinishFixture(t)
			input := FinishInput{BaseTag: "v1.0.0", DeleteBranch: true}
			switch state {
			case "missing_base":
				input.BaseTag = ""
			case "bad_base":
				input.BaseTag = "bad tag"
			case "nonancestor":
				testGit(t, f.seed, "tag", "v2.0.0", "main")
				testGit(t, f.seed, "push", "origin", "v2.0.0")
				input.BaseTag = "v2.0.0"
			case "no_commits":
				testGit(t, f.dir, "switch", "-c", "hotfix/empty", "v1.0.0")
			case "merge":
				testGit(t, f.dir, "switch", "-c", "other", "v1.0.0")
				commitTestFile(t, f.dir, "other.txt", "other\n")
				testGit(t, f.dir, "switch", "hotfix/login")
				testGit(t, f.dir, "merge", "--no-ff", "--no-edit", "other")
			case "dirty":
				if err := os.WriteFile(filepath.Join(f.dir, "unfinished.txt"), []byte("unfinished\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			remote := testGit(t, f.remote, "show-ref")
			branch := testGit(t, f.dir, "branch", "--show-current")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), input)
			if err == nil || (result != nil && (result.BranchDeleted || len(result.IntegratedInto) != 0 || len(result.Pushes) != 0)) {
				t.Fatalf("应在同步修复前拒绝无效状态: %+v, %v", result, err)
			}
			if testGit(t, f.remote, "show-ref") != remote || testGit(t, f.dir, "branch", "--show-current") != branch {
				t.Fatal("无效输入不能改变远端或切换分支")
			}
		})
	}
}

func TestLocalFeatureHotfixFinishDoesNotForcePushConcurrentUpdate(t *testing.T) {
	f := newHotfixFinishFixture(t)
	commitTestFile(t, f.seed, "concurrent.txt", "another developer\n")
	remoteTip := testGit(t, f.seed, "rev-parse", "HEAD")
	writeTestHook(t, filepath.Join(f.dir, ".git"), "pre-push",
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR\n"+
			"git -C "+shellQuoteTest(f.seed)+" push --no-verify origin dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0", DeleteBranch: true})
	if err == nil || len(result.Pushes) != 2 || !result.Pushes[0].Pushed || result.Pushes[1].Pushed || result.BranchDeleted {
		t.Fatalf("应保留 hotfix 推送成功、dev 并发更新后推送失败的结果: %+v, %v", result, err)
	}
	if testGit(t, f.remote, "rev-parse", "dev") != remoteTip || testGit(t, f.dir, "branch", "--list", "hotfix/login") == "" {
		t.Fatal("不能覆盖其他开发者的提交，也不能删除本地修复分支")
	}
}

func TestLocalFeatureHotfixFinishStopsWhenHotfixPushFails(t *testing.T) {
	for _, state := range []string{"rejected", "diverged_remote"} {
		t.Run(state, func(t *testing.T) {
			f := newHotfixFinishFixture(t)
			if state == "rejected" {
				writeTestHook(t, f.remote, "pre-receive", "exit 1")
			} else {
				testGit(t, f.seed, "switch", "-c", "hotfix/login", "v1.0.0")
				commitTestFile(t, f.seed, "remote-fix.txt", "another repair\n")
				testGit(t, f.seed, "push", "origin", "hotfix/login")
			}
			remote := testGit(t, f.remote, "show-ref")
			local := testGit(t, f.dir, "rev-parse", "hotfix/login")
			result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0", DeleteBranch: true})
			if err == nil || !slices.Equal(result.Pushes, []PushResult{{Remote: "origin", Branch: "hotfix/login"}}) ||
				!slices.Equal(result.IntegratedInto, []string{"main", "dev"}) || result.BranchDeleted || slices.Contains(result.CompletedSteps, "push_hotfix_branch") {
				t.Fatalf("本地两侧集成后，hotfix 推送失败必须停止后续推送: %+v, %v", result, err)
			}
			if testGit(t, f.remote, "show-ref") != remote || testGit(t, f.dir, "rev-parse", "hotfix/login") != local ||
				testGit(t, f.dir, "branch", "--show-current") != "dev" {
				t.Fatal("不能强推覆盖远端，须保留修复分支和本地集成现场")
			}
		})
	}
}

func TestLocalFeatureHotfixFinishDoesNotPushWhenMainDiverged(t *testing.T) {
	f := newHotfixFinishFixture(t)
	testGit(t, f.dir, "switch", "-c", "main", "v1.0.0")
	commitTestFile(t, f.dir, "local.txt", "local\n")
	testGit(t, f.dir, "switch", "hotfix/login")
	before := testGit(t, f.remote, "show-ref")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0"})
	if !errors.Is(err, ErrBranchDiverged) || len(result.Pushes) != 0 || len(result.IntegratedInto) != 0 {
		t.Fatalf("main 分叉时不能推送任何分支: %+v, %v", result, err)
	}
	if testGit(t, f.remote, "show-ref") != before {
		t.Fatal("本地分叉不能造成远端更新")
	}
}

func TestLocalFeatureHotfixFinishRejectsHotfixAsRemoteTarget(t *testing.T) {
	f := newHotfixFinishFixture(t)
	remote := testGit(t, f.remote, "show-ref")
	config := LocalFeatureConfig{RemoteMainBranch: "hotfix/login"}
	result, err := testLocalFeature(f.dir, config).Finish(context.Background(), FinishInput{BaseTag: "v1.0.0"})
	if err == nil || len(result.Pushes) != 0 || testGit(t, f.remote, "show-ref") != remote {
		t.Fatalf("目标分支不能覆盖远端 hotfix: %+v, %v", result, err)
	}
}
