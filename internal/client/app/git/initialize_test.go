package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareDevelopmentBranch(t *testing.T) {
	for _, mode := range []string{"existing", "create", "missing_remote_branch", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			local, remote, input := newInitializeFixture(t)
			if _, err := InitializeRepository(context.Background(), local, input); err != nil {
				t.Fatal(err)
			}
			if mode == "existing" {
				// 已有本地提交不能在准备分支时被重置到远端。
				testGit(t, local, "commit", "--allow-empty", "-m", "local development")
			}
			devHead := testGit(t, local, "rev-parse", "dev")
			testGit(t, local, "switch", "main")
			testGit(t, local, "remote", "rename", "origin", "upstream")
			if mode == "create" {
				testGit(t, local, "branch", "-D", "dev")
			}
			remoteRefs := testGit(t, remote, "show-ref")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			branch := "dev"
			if mode == "missing_remote_branch" {
				branch = "missing"
			}
			if mode == "canceled" {
				cancel()
			}
			err := PrepareDevelopmentBranch(ctx, local, "upstream", branch)
			if mode == "missing_remote_branch" || mode == "canceled" {
				if err == nil || testGit(t, local, "branch", "--show-current") != "main" {
					t.Fatalf("错误时应保留当前分支: %v", err)
				}
				if mode == "missing_remote_branch" && !strings.Contains(err.Error(), "upstream/missing") {
					t.Fatalf("应指出缺失的远端分支: %v", err)
				}
			} else if err != nil || testGit(t, local, "branch", "--show-current") != "dev" || testGit(t, local, "rev-parse", "--abbrev-ref", "dev@{upstream}") != "upstream/dev" {
				t.Fatalf("应切换并跟踪配置的远端: %v", err)
			}
			if testGit(t, local, "rev-parse", "dev") != devHead || testGit(t, remote, "show-ref") != remoteRefs {
				t.Fatal("不能重写本地开发提交或推送到远端")
			}
		})
	}
}

func newInitializeFixture(t *testing.T) (local, remote string, input InitializeInput) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	remote = filepath.Join(root, "remote.git")
	local = filepath.Join(root, "local")
	testGit(t, root, "init", "--bare", "--initial-branch=master", remote)
	testGit(t, root, "clone", remote, local)
	setTestIdentity(t, local)
	if err := os.WriteFile(filepath.Join(local, "dexo.yaml"), []byte("git:\n  workflow: local-feature\n  remote: origin\n  branches:\n    main: main\n    dev: dev\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return local, remote, InitializeInput{ConfigFile: "dexo.yaml", Remote: "origin", MainBranch: "main", DevBranch: "dev"}
}

func TestInitializeRepository(t *testing.T) {
	local, remote, input := newInitializeFixture(t)
	result, err := InitializeRepository(context.Background(), local, input)
	if err != nil || len(result.CompletedSteps) != 4 {
		t.Fatalf("初始化失败: %+v / %v", result, err)
	}
	commit := testGit(t, local, "rev-parse", "refs/heads/main")
	for _, branch := range []string{"main", "dev"} {
		if testGit(t, remote, "rev-parse", "refs/heads/"+branch) != commit || testGit(t, local, "rev-parse", "refs/heads/"+branch) != commit {
			t.Fatal("主干、开发分支本地与远端应指向同一次初始化提交")
		}
		if testGit(t, local, "rev-parse", "--abbrev-ref", branch+"@{upstream}") != "origin/"+branch {
			t.Fatalf("%s 必须跟踪正确的 origin 上游", branch)
		}
	}
	if testGit(t, local, "branch", "--show-current") != "dev" {
		t.Fatal("初始化完成后应位于 dev")
	}
	if testGit(t, local, "rev-list", "--count", "main") != "1" || testGit(t, remote, "ls-tree", "--name-only", "main") != "dexo.yaml" {
		t.Fatal("首次提交应只有 dexo.yaml")
	}
	clean, err := NewClient(local).IsClean(context.Background())
	if err != nil || !clean {
		t.Fatal("新项目完成初始化后应保持工作区干净")
	}
	if _, err := InitializeRepository(context.Background(), local, input); err == nil || !strings.Contains(err.Error(), "已有提交") {
		t.Fatalf("不能对已完成或已提交的仓库重复创建首次提交: %v", err)
	}
	if testGit(t, local, "rev-list", "--count", "main") != "1" {
		t.Fatal("重复调用不能产生新提交")
	}
}

func TestInitializeRepositoryDoesNotIncludeOtherFiles(t *testing.T) {
	local, remote, input := newInitializeFixture(t)
	if err := os.WriteFile(filepath.Join(local, "private.txt"), []byte("not part of initialization"), 0600); err != nil {
		t.Fatal(err)
	}
	testGit(t, local, "add", "private.txt")
	if _, err := InitializeRepository(context.Background(), local, input); err != nil {
		t.Fatal(err)
	}
	if testGit(t, remote, "ls-tree", "--name-only", "main") != "dexo.yaml" {
		t.Fatal("其他已暂存文件不能混入首次提交或被推送")
	}
	if !strings.Contains(testGit(t, local, "status", "--porcelain"), "private.txt") {
		t.Fatal("应保留用户自己的暂存内容")
	}
}

func TestInitializeRepositoryPushFailure(t *testing.T) {
	for _, rejected := range []string{"main", "dev"} {
		t.Run(rejected, func(t *testing.T) {
			local, remote, input := newInitializeFixture(t)
			hook := "#!/bin/sh\nwhile read old new ref; do\n  [ \"$ref\" = refs/heads/" + rejected + " ] && exit 1\ndone\nexit 0\n"
			if err := os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte(hook), 0700); err != nil {
				t.Fatal(err)
			}
			result, err := InitializeRepository(context.Background(), local, input)
			wantSteps, wantBranch := 1, "main"
			if rejected == "dev" {
				wantSteps, wantBranch = 3, "dev"
			}
			if err == nil || len(result.CompletedSteps) != wantSteps || testGit(t, local, "branch", "--show-current") != wantBranch {
				t.Fatalf("推送失败应保留准确步骤和现场: %+v / %v", result, err)
			}
			if testGit(t, local, "rev-list", "--count", "main") != "1" {
				t.Fatal("首次提交必须保留")
			}
			exists, err := NewClient(remote).RefExists(context.Background(), "refs/heads/"+rejected)
			if err != nil || exists {
				t.Fatal("被拒绝的推送不能更新远端分支")
			}
			if rejected == "dev" && testGit(t, remote, "rev-parse", "main") != testGit(t, local, "rev-parse", "main") {
				t.Fatal("dev 推送失败不能回滚已推送的 main")
			}
		})
	}
}

func TestInitializeRepositoryPreservesExistingHistory(t *testing.T) {
	f := newStartFixture(t)
	beforeLocal, beforeRemote := testGit(t, f.dir, "show-ref"), testGit(t, f.remote, "show-ref")
	_, err := InitializeRepository(context.Background(), f.dir, InitializeInput{ConfigFile: "dexo.yaml", Remote: "origin", MainBranch: "main", DevBranch: "dev"})
	if err == nil || !strings.Contains(err.Error(), "已有提交") {
		t.Fatalf("存量仓库不能进入首次提交流程: %v", err)
	}
	if testGit(t, f.dir, "show-ref") != beforeLocal || testGit(t, f.remote, "show-ref") != beforeRemote {
		t.Fatal("不能修改存量项目的本地或远端分支")
	}
}

func TestInitializeRepositoryCanceled(t *testing.T) {
	local, _, input := newInitializeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := InitializeRepository(ctx, local, input)
	if !errors.Is(err, context.Canceled) || len(result.CompletedSteps) != 0 {
		t.Fatalf("取消后不能执行 Git 初始化操作: %+v / %v", result, err)
	}
	hasCommits, err := NewClient(local).HasCommits(context.Background())
	if err != nil || hasCommits {
		t.Fatal("取消后不能创建首次提交")
	}
}
