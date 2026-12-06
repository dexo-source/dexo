package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	projectconfig "dexo/internal/client/config"
)

func writeCLIProjectConfig(t *testing.T, local, content string) {
	t.Helper()
	// 配置使用本地排除规则，避免向测试提交中混入与待验证修复无关的文件。
	excludePath := filepath.Join(local, ".git", "info", "exclude")
	exclude, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excludePath, append(exclude, []byte("\n"+projectconfig.FileName+"\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, projectconfig.FileName), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func executeGitConfigCommand(t *testing.T, args []string, input string) (output, diagnostics string, err error) {
	t.Helper()
	var out, diag bytes.Buffer
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	root := NewRootCommand()
	root.AddCommand(NewAuthCommand(logger), NewGitCommand(logger))
	root.SetArgs(append([]string{}, args...))
	root.SetIn(iotest.OneByteReader(strings.NewReader(input)))
	root.SetOut(&out)
	root.SetErr(&diag)
	err = root.ExecuteContext(context.Background())
	return out.String(), diag.String(), err
}

func TestGitCommandUsesNestedRepository(t *testing.T) {
	parent, remote := newCLIStartRepository(t, "integration")
	parentBefore := cliTestGit(t, parent, "show-ref")
	// 父项目配置不可用时，也不能影响独立嵌套仓库。
	writeCLIProjectConfig(t, parent, "invalid: [\n")
	nested := filepath.Join(parent, "nested")
	cliTestGit(t, parent, "clone", remote, nested)
	writeCLIProjectConfig(t, nested, "git:\n  branches:\n    dev: integration\n")
	subdir := filepath.Join(nested, "src")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(subdir)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "start", "login", "--type", "feature"}, "")
	if err != nil {
		t.Fatalf("应使用最近的嵌套仓库及其配置: %v / %s", err, diagnostics)
	}
	if !strings.Contains(output, "基于 integration") || cliTestGit(t, nested, "branch", "--show-current") != "feat/login" {
		t.Fatalf("应在嵌套仓库创建功能分支: %s", output)
	}
	if cliTestGit(t, parent, "show-ref") != parentBefore {
		t.Fatal("不能修改父仓库的分支")
	}
}

func TestGitCommandsUseProjectConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		input string
	}{
		{name: "start_feature", args: []string{"git", "start", "login", "--type", "feature"}},
		{name: "start_hotfix", args: []string{"git", "start", "login", "--type", "hotfix"}},
		{name: "sync", args: []string{"git", "sync"}},
		{name: "finish_feature", args: []string{"git", "finish", "--delete-branch=false"}},
		{name: "finish_hotfix", args: []string{"git", "finish", "--base-tag", "v1.0.0"}},
		{name: "root_menu", args: []string{}, input: "2\n1\n1\nlogin\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			var local, remote string
			if tc.name == "finish_hotfix" {
				local, remote = newCLIHotfixFinishRepository(t)
				cliTestGit(t, remote, "update-ref", "refs/heads/stable", cliTestGit(t, remote, "rev-parse", "main"))
				cliTestGit(t, remote, "update-ref", "refs/heads/integration", cliTestGit(t, remote, "rev-parse", "dev"))
			} else {
				local, remote = newCLIStartRepository(t, "integration")
			}
			cliTestGit(t, local, "remote", "rename", "origin", "team")
			switch tc.name {
			case "start_hotfix":
				cliTestGit(t, local, "tag", "v1.0.0")
				cliTestGit(t, local, "push", "team", "v1.0.0")
			case "sync", "finish_feature":
				cliTestGit(t, local, "switch", "-c", "feat/login")
				cliCommitFile(t, local, "feature.txt", "feature\n")
				seed := filepath.Join(filepath.Dir(local), "seed")
				cliCommitFile(t, seed, "remote.txt", "remote\n")
				cliTestGit(t, seed, "push", "origin", "integration")
			}
			writeCLIProjectConfig(t, local, "git:\n  workflow: local-feature\n  remote: team\n  branches:\n    main: stable\n    dev: integration\n")
			subdir := filepath.Join(local, "nested")
			if err := os.Mkdir(subdir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(subdir, projectconfig.FileName), []byte("invalid: [\n"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(subdir)
			output, diagnostics, err := executeGitConfigCommand(t, tc.args, tc.input)
			if err != nil {
				t.Fatalf("应读取工作区根目录配置，命令行默认值和子目录文件不应覆盖它: %v / %s", err, diagnostics)
			}
			switch tc.name {
			case "start_feature", "root_menu":
				if !strings.Contains(output, "基于 integration") || cliTestGit(t, local, "rev-parse", "feat/login") != cliTestGit(t, remote, "rev-parse", "integration") {
					t.Fatalf("Start 应使用配置中的开发分支: %s", output)
				}
			case "start_hotfix":
				if !strings.Contains(output, "基于 Tag v1.0.0") || cliTestGit(t, local, "rev-parse", "hotfix/login") != cliTestGit(t, remote, "rev-parse", "refs/tags/v1.0.0") {
					t.Fatalf("hotfix Start 应使用配置中的远端: %s", output)
				}
			case "sync":
				if !strings.Contains(output, "开发分支 \"integration\"") || cliTestGit(t, local, "rev-parse", "HEAD^") != cliTestGit(t, remote, "rev-parse", "integration") {
					t.Fatalf("Sync 应使用配置同步并 rebase: %s", output)
				}
			case "finish_feature":
				if !strings.Contains(output, "team/integration") || cliTestGit(t, local, "rev-parse", "feat/login") != cliTestGit(t, remote, "rev-parse", "integration") {
					t.Fatalf("feature Finish 应向配置中的远端分支推送: %s", output)
				}
			case "finish_hotfix":
				if !strings.Contains(output, "team/hotfix/login、team/integration、team/stable") {
					t.Fatalf("hotfix Finish 应使用配置中的 main/dev: %s", output)
				}
				for _, branch := range []string{"stable", "integration"} {
					if cliTestGit(t, remote, "show", branch+":"+cliHotfixFile) != "final fix" {
						t.Fatal("修复应推送到配置指定的两个分支")
					}
				}
			}
		})
	}
}

func TestGitExplicitDefaultsOverrideProjectConfig(t *testing.T) {
	local, remote := newCLIHotfixFinishRepository(t)
	writeCLIProjectConfig(t, local, "git:\n  workflow: another-flow\n  remote: missing\n  branches:\n    main: production\n    dev: integration\n")
	t.Chdir(local)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "finish", "--base-tag", "v1.0.0",
		"--workflow", "local-feature", "--remote", "origin", "--local-main", "main", "--remote-main", "main", "--local-dev", "dev", "--remote-dev", "dev"}, "")
	if err != nil || !strings.Contains(output, "origin/hotfix/login、origin/dev、origin/main") {
		t.Fatalf("显式传入默认值也必须覆盖文件配置: %s / %s / %v", output, diagnostics, err)
	}
	for _, branch := range []string{"main", "dev"} {
		if cliTestGit(t, remote, "show", branch+":"+cliHotfixFile) != "final fix" {
			t.Fatal("命令行指定的目标分支应获得修复提交")
		}
	}
}

func TestGitPartialFlagsPreserveOtherProjectSettings(t *testing.T) {
	local, remote := newCLIStartRepository(t, "integration")
	writeCLIProjectConfig(t, local, "git:\n  remote: missing\n  branches:\n    dev: integration\n")
	t.Chdir(local)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "start", "login", "--type", "feature", "--remote", "origin", "--local-dev", "dev"}, "")
	if err != nil || !strings.Contains(output, "基于 dev") || cliTestGit(t, local, "rev-parse", "dev") != cliTestGit(t, remote, "rev-parse", "integration") {
		t.Fatalf("只应覆盖 remote 和 local-dev，remote-dev 应继续使用配置值 integration: %s / %s / %v", output, diagnostics, err)
	}
}

func TestGitConfigErrorsStopBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		args    []string
		message string
	}{
		{name: "malformed_start", content: "git: [\n", args: []string{"start", "login", "--type", "feature"}, message: "解析配置文件"},
		{name: "unknown_field_sync", content: "git:\n  remtoe: team\n", args: []string{"sync"}, message: "remtoe"},
		{name: "malformed_finish", content: "git: [\n", args: []string{"finish", "--delete-branch=false"}, message: "解析配置文件"},
		{name: "malformed_promote", content: "git: [\n", args: []string{"promote"}, message: "解析配置文件"},
		{name: "promote_empty_remote", args: []string{"promote", "--remote="}, message: "--remote 不能为空"},
		{name: "promote_unsupported_workflow", content: "git:\n  workflow: other-flow\n", args: []string{"promote"}, message: "不支持的 Git 工作流"},
		{name: "unsupported_workflow_file", content: "git:\n  workflow: git-flow\n", args: []string{"sync"}, message: "不支持的 Git 工作流"},
		{name: "unsupported_workflow_flag", args: []string{"sync", "--workflow", "git-flow"}, message: "不支持的 Git 工作流"},
		{name: "empty_workflow", args: []string{"sync", "--workflow="}, message: "不支持的 Git 工作流"},
		{name: "empty_remote", args: []string{"sync", "--remote="}, message: "--remote 不能为空"},
		{name: "empty_local_dev", args: []string{"sync", "--local-dev="}, message: "--local-dev 不能为空"},
		{name: "empty_remote_dev", args: []string{"sync", "--remote-dev="}, message: "--remote-dev 不能为空"},
		{name: "empty_local_main", args: []string{"finish", "--delete-branch=false", "--local-main="}, message: "--local-main 不能为空"},
		{name: "empty_remote_main", args: []string{"finish", "--delete-branch=false", "--remote-main="}, message: "--remote-main 不能为空"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, remote := newCLIStartRepository(t, "dev")
			branch := "feat/current"
			cliTestGit(t, local, "switch", "-c", branch)
			cliCommitFile(t, local, "feature.txt", "feature\n")
			writeCLIProjectConfig(t, local, tc.content)
			localBefore := cliTestGit(t, local, "show-ref")
			remoteBefore := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			output, _, err := executeGitConfigCommand(t, append([]string{"git"}, tc.args...), "")
			if err == nil || !strings.Contains(err.Error(), tc.message) || output != "" {
				t.Fatalf("配置错误应明确失败，不使用默认值继续执行: %s / %v", output, err)
			}
			if cliTestGit(t, local, "show-ref") != localBefore || cliTestGit(t, remote, "show-ref") != remoteBefore || cliTestGit(t, local, "branch", "--show-current") != branch {
				t.Fatal("配置错误不应修改本地分支、远端跟踪引用或远端仓库")
			}
		})
	}
}
