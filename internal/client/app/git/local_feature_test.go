package git

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type startFixture struct {
	remote string
	seed   string
	dir    string
}

func newStartFixture(t *testing.T) startFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	f := startFixture{remote: filepath.Join(root, "remote.git"), seed: filepath.Join(root, "seed"), dir: filepath.Join(root, "local")}
	testGit(t, root, "init", "--bare", "--initial-branch=dev", f.remote)
	testGit(t, root, "init", "--initial-branch=dev", f.seed)
	setTestIdentity(t, f.seed)
	commitTestFile(t, f.seed, "README.md", "initial\n")
	testGit(t, f.seed, "remote", "add", "origin", f.remote)
	testGit(t, f.seed, "push", "-u", "origin", "dev")
	testGit(t, root, "clone", f.remote, f.dir)
	setTestIdentity(t, f.dir)
	return f
}

func setTestIdentity(t *testing.T, dir string) {
	t.Helper()
	testGit(t, dir, "config", "user.name", "Dexo Test")
	testGit(t, dir, "config", "user.email", "dexo@example.invalid")
}

func commitTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "--", name)
	testGit(t, dir, "commit", "-m", "update "+name)
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func testLocalFeature(dir string, config LocalFeatureConfig) *LocalFeatureWorkflow {
	return NewLocalFeatureWorkflow(NewClient(dir), config, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestLocalFeatureStartCreatesFromUpdatedBase(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/previous")
	commitTestFile(t, f.dir, "旧目录/file.txt", "previous task\n")
	previous := testGit(t, f.dir, "rev-parse", "HEAD")
	testGit(t, f.dir, "config", "branch.autoSetupMerge", "always")
	commitTestFile(t, f.seed, "remote.txt", "new remote commit\n")
	testGit(t, f.seed, "push", "origin", "dev")
	want := testGit(t, f.seed, "rev-parse", "HEAD")
	workflow := testLocalFeature(filepath.Join(f.dir, "旧目录"), LocalFeatureConfig{LocalDevBranch: "dev0"})
	result, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: " login "})
	if err != nil {
		t.Fatal(err)
	}
	if result.Branch != "feat/login" || result.BaseBranch != "dev0" || result.Type != TaskTypeFeature {
		t.Fatalf("创建结果不符: %+v", result)
	}
	if testGit(t, f.dir, "branch", "--show-current") != "feat/login" ||
		testGit(t, f.dir, "rev-parse", "HEAD") != want || testGit(t, f.dir, "rev-parse", "dev0") != want {
		t.Fatal("应从更新后的本地开发分支创建并切换功能分支")
	}
	if testGit(t, f.dir, "rev-parse", "feat/previous") != previous {
		t.Fatal("不应改写原任务分支")
	}
	if testGit(t, f.dir, "for-each-ref", "--format=%(upstream)", "refs/heads/feat/login") != "" {
		t.Fatal("本地功能分支不应自动跟踪远端分支")
	}
	if testGit(t, f.remote, "for-each-ref", "--format=%(refname)", "refs/heads/") != "refs/heads/dev" {
		t.Fatal("不应向远端创建功能分支")
	}
}

func TestLocalFeatureStartFastForwardsExistingBase(t *testing.T) {
	f := newStartFixture(t)
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	want := testGit(t, f.seed, "rev-parse", "HEAD")
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if testGit(t, f.dir, "rev-parse", "dev") != want || testGit(t, f.dir, "rev-parse", "HEAD") != want {
		t.Fatal("已有开发分支应快进到远端最新提交")
	}
}

func TestLocalFeatureStartPreservesAheadBase(t *testing.T) {
	f := newStartFixture(t)
	remote := testGit(t, f.remote, "rev-parse", "dev")
	commitTestFile(t, f.dir, "local.txt", "local\n")
	want := testGit(t, f.dir, "rev-parse", "dev")
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != want || testGit(t, f.remote, "rev-parse", "dev") != remote {
		t.Fatal("应保留本地未推送提交，不自动推送开发分支")
	}
}

func TestLocalFeatureStartRejectsDirtyWorktree(t *testing.T) {
	for _, state := range []string{"untracked", "unstaged", "staged"} {
		t.Run(state, func(t *testing.T) {
			f := newStartFixture(t)
			name := "README.md"
			if state == "untracked" {
				name = "未提交 文件.txt"
			}
			if err := os.WriteFile(filepath.Join(f.dir, name), []byte("unfinished\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if state == "staged" {
				testGit(t, f.dir, "add", "--", name)
			}
			_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
			if !errors.Is(err, ErrDirtyWorktree) {
				t.Fatalf("应拒绝未提交修改: %v", err)
			}
			if testGit(t, f.dir, "branch", "--show-current") != "dev" {
				t.Fatal("不应切换分支")
			}
			content, readErr := os.ReadFile(filepath.Join(f.dir, name))
			if readErr != nil || string(content) != "unfinished\n" {
				t.Fatal("不应丢弃工作区修改")
			}
		})
	}
}

func TestLocalFeatureStartRejectsExistingBranchBeforeFetch(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "branch", "feat/login")
	previous := testGit(t, f.dir, "rev-parse", "origin/dev")
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if !errors.Is(err, ErrBranchExists) || testGit(t, f.dir, "rev-parse", "origin/dev") != previous {
		t.Fatalf("分支重名时应在 fetch 前停止: %v", err)
	}
}

func TestLocalFeatureStartRejectsDivergedBase(t *testing.T) {
	f := newStartFixture(t)
	commitTestFile(t, f.dir, "local.txt", "local\n")
	before := testGit(t, f.dir, "rev-parse", "dev")
	commitTestFile(t, f.seed, "remote.txt", "remote\n")
	testGit(t, f.seed, "push", "origin", "dev")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if !errors.Is(err, ErrBranchDiverged) {
		t.Fatalf("应拒绝分叉的开发分支: %v", err)
	}
	if testGit(t, f.dir, "rev-parse", "dev") != before || testGit(t, f.dir, "branch", "--show-current") != "dev" {
		t.Fatal("不应重写或合并分叉的开发分支")
	}
	if !slices.Contains(result.CompletedSteps, "fetch") || slices.Contains(result.CompletedSteps, "sync_base_branch") {
		t.Fatalf("应返回已经完成的步骤: %+v", result)
	}
}

func TestLocalFeatureStartRejectsRebaseInProgress(t *testing.T) {
	f := newStartFixture(t)
	testGit(t, f.dir, "switch", "-c", "feat/previous")
	commitTestFile(t, f.dir, "README.md", "feature\n")
	testGit(t, f.dir, "switch", "dev")
	commitTestFile(t, f.dir, "README.md", "dev\n")
	testGit(t, f.dir, "switch", "feat/previous")
	command := exec.Command("git", "rebase", "dev")
	command.Dir = f.dir
	if output, err := command.CombinedOutput(); err == nil {
		t.Fatalf("测试应制造真实 rebase 冲突: %s", output)
	}
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if !errors.Is(err, ErrOperationInProgress) {
		t.Fatalf("应拒绝未完成的 Git 操作: %v", err)
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != before {
		t.Fatal("不应改变冲突现场")
	}
}

func TestLocalFeatureStartFetchFailureDoesNotCreateBranch(t *testing.T) {
	f := newStartFixture(t)
	before := testGit(t, f.dir, "rev-parse", "HEAD")
	result, err := testLocalFeature(f.dir, LocalFeatureConfig{Remote: "missing"}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if err == nil || slices.Contains(result.CompletedSteps, "fetch") {
		t.Fatal("远端不可用时应停止并返回错误")
	}
	if testGit(t, f.dir, "rev-parse", "HEAD") != before || testGit(t, f.dir, "branch", "--list", "feat/login") != "" {
		t.Fatal("fetch 失败后不应创建分支或改变 HEAD")
	}
}

func TestLocalFeatureStartValidationAndCancellation(t *testing.T) {
	workflow := testLocalFeature(t.TempDir(), LocalFeatureConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := workflow.Start(ctx, StartInput{Type: TaskTypeFeature, Name: "login"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	if _, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeRelease, Name: "release"}); !errors.Is(err, ErrUnsupportedTaskType) {
		t.Fatalf("暂不支持 release: %v", err)
	}
	if _, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: " "}); err == nil {
		t.Fatal("应拒绝空任务名称")
	}
	if _, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"}); err == nil {
		t.Fatal("应拒绝非 Git 仓库")
	}
}

func TestLocalFeatureStartPreservesIgnoredFile(t *testing.T) {
	f := newStartFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, ".git", "info", "exclude"), []byte("secret.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "secret.txt"), []byte("local secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := testGit(t, f.dir, "rev-parse", "dev")
	commitTestFile(t, f.seed, "secret.txt", "remote content\n")
	testGit(t, f.seed, "push", "origin", "dev")
	_, err := testLocalFeature(f.dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if err == nil {
		t.Fatal("更新开发分支会覆盖被忽略文件时应停止")
	}
	content, readErr := os.ReadFile(filepath.Join(f.dir, "secret.txt"))
	if readErr != nil || string(content) != "local secret\n" || testGit(t, f.dir, "rev-parse", "dev") != before {
		t.Fatal("不应覆盖被忽略文件或改写开发分支")
	}
}

func TestLocalFeatureStartWithUnbornBranch(t *testing.T) {
	f := newStartFixture(t)
	dir := filepath.Join(t.TempDir(), "empty")
	testGit(t, filepath.Dir(dir), "init", "--initial-branch=dev", dir)
	testGit(t, dir, "remote", "add", "origin", f.remote)
	_, err := testLocalFeature(dir, LocalFeatureConfig{}).Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if testGit(t, dir, "branch", "--show-current") != "feat/login" ||
		testGit(t, dir, "rev-parse", "HEAD") != testGit(t, f.remote, "rev-parse", "dev") {
		t.Fatal("应从已有远端开发分支建立本地开发分支和功能分支")
	}
}

func TestLocalFeatureStartRejectsInvalidBranchName(t *testing.T) {
	f := newStartFixture(t)
	workflow := testLocalFeature(f.dir, LocalFeatureConfig{})
	for _, name := range []string{"bad name", "/login", "login..other", "login\nother"} {
		if result, err := workflow.Start(context.Background(), StartInput{Type: TaskTypeFeature, Name: name}); err == nil || result != nil {
			t.Fatalf("分支名称 %q 无效时应在执行前返回错误", name)
		}
	}
	if testGit(t, f.dir, "branch", "--show-current") != "dev" {
		t.Fatal("无效输入不应改变当前分支")
	}
}
