package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestGitStartHotfixCommand(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		input string
	}{
		{name: "direct", args: []string{"login-error", "--type", "hotfix"}},
		{name: "type_menu", args: []string{"login-error"}, input: "2\n"},
		{name: "name_prompt", args: []string{"--type", "hotfix"}, input: "login-error\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb") // 使用 Huh 自带的无障碍输入模式测试交互。
			local, remote := newCLIStartRepository(t, "dev")
			cliTestGit(t, local, "tag", "v1.9.0")
			cliCommitFile(t, local, "release.txt", "released\n")
			want := cliTestGit(t, local, "rev-parse", "HEAD")
			cliTestGit(t, local, "tag", "v1.10.0")
			cliTestGit(t, local, "push", "origin", "--tags")
			cliCommitFile(t, local, "unfinished-feature.txt", "not released\n")
			cliTestGit(t, local, "push", "origin", "dev")
			cliTestGit(t, local, "tag", "v99.0.0")
			cliTestGit(t, local, "remote", "add", "team", remote)
			before := cliTestGit(t, remote, "show-ref")
			dev := cliTestGit(t, local, "rev-parse", "dev")
			t.Chdir(local)
			var output, prompts bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			args := append([]string{"git", "start"}, tc.args...)
			root.SetArgs(append(args, "--remote", "team"))
			root.SetIn(strings.NewReader(tc.input))
			root.SetOut(&output)
			root.SetErr(&prompts)
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != "hotfix/login-error" || cliTestGit(t, local, "rev-parse", "HEAD") != want {
				t.Fatal("命令应从最新远端 Tag 创建并切换到修复分支")
			}
			if !strings.Contains(output.String(), `已创建并切换到修复分支 "hotfix/login-error"（基于 Tag v1.10.0）`) {
				t.Fatalf("应展示实际修复分支和 Tag: %s", output.String())
			}
			if cliTestGit(t, remote, "show-ref") != before || cliTestGit(t, local, "rev-parse", "dev") != dev {
				t.Fatal("Start 不应推送或改写开发分支")
			}
			if tc.name == "type_menu" && !strings.Contains(prompts.String(), "选择分支类型") {
				t.Fatal("未指定类型时应展示分支类型选择")
			}
			if tc.name == "name_prompt" && !strings.Contains(prompts.String(), "修复名称") {
				t.Fatal("未指定修复名称时应单独提示输入")
			}
			if tc.name == "direct" && prompts.Len() != 0 {
				t.Fatalf("提供类型和名称后不应再询问: %s", prompts.String())
			}
		})
	}
}

func TestGitStartFeatureMenu(t *testing.T) {
	t.Setenv("TERM", "dumb")
	local, _ := newCLIStartRepository(t, "dev")
	t.Chdir(local)
	var output bytes.Buffer
	root := NewRootCommand()
	root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
	root.SetArgs([]string{"git", "start", "login"})
	root.SetIn(strings.NewReader("1\n"))
	root.SetOut(&output)
	var prompts bytes.Buffer
	root.SetErr(&prompts)
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cliTestGit(t, local, "branch", "--show-current") != "feat/login" || !strings.Contains(output.String(), "基于 dev") {
		t.Fatalf("选择功能分支应继续走原有 feature Start: %s", output.String())
	}
	if !strings.Contains(prompts.String(), "选择分支类型") {
		t.Fatalf("应交互选择功能分支类型: %s", prompts.String())
	}
}

func TestGitStartHotfixTagFailure(t *testing.T) {
	for _, state := range []string{"no_tags", "tag_conflict"} {
		t.Run(state, func(t *testing.T) {
			local, remote := newCLIStartRepository(t, "dev")
			if state == "tag_conflict" {
				initial := cliTestGit(t, local, "rev-parse", "HEAD")
				cliCommitFile(t, local, "release.txt", "release\n")
				cliTestGit(t, local, "tag", "v1.0.0")
				cliTestGit(t, local, "push", "origin", "v1.0.0")
				cliTestGit(t, local, "tag", "-f", "v1.0.0", initial)
			}
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			var output, diagnostics bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			root.SetArgs([]string{"git", "start", "login", "--type", "hotfix"})
			root.SetOut(&output)
			root.SetErr(&diagnostics)
			if err := root.ExecuteContext(context.Background()); err == nil {
				t.Fatal("没有 Tag 或获取失败时应返回错误")
			}
			if output.Len() != 0 || !strings.Contains(diagnostics.String(), "仓库检查 → 工作区检查") ||
				strings.Contains(diagnostics.String(), "获取远端 Tag") || strings.Contains(diagnostics.String(), "创建本地分支") {
				t.Fatalf("应准确展示失败前完成的步骤: %s / %s", output.String(), diagnostics.String())
			}
			if state == "tag_conflict" && !strings.Contains(diagnostics.String(), "查询远端最新 Tag") {
				t.Fatalf("应展示已完成的 Tag 查询: %s", diagnostics.String())
			}
			if cliTestGit(t, local, "branch", "--show-current") != "dev" || cliTestGit(t, local, "branch", "--list", "hotfix/login") != "" || cliTestGit(t, remote, "show-ref") != before {
				t.Fatal("失败不应创建修复分支或修改远端")
			}
		})
	}
}

func TestGitStartRejectsInvalidType(t *testing.T) {
	for _, taskType := range []string{"release", "", "typo"} {
		t.Run("type="+taskType, func(t *testing.T) {
			local, remote := newCLIStartRepository(t, "dev")
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			var output, diagnostics bytes.Buffer
			root := NewRootCommand()
			root.AddCommand(NewGitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			root.SetArgs([]string{"git", "start", "--type=" + taskType})
			root.SetOut(&output)
			root.SetErr(&diagnostics)
			if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "请使用 feature 或 hotfix") {
				t.Fatalf("应在表单和 Git 操作前拒绝无效类型: %v", err)
			}
			if output.Len() != 0 || diagnostics.Len() != 0 || cliTestGit(t, remote, "show-ref") != before || cliTestGit(t, local, "branch", "--show-current") != "dev" {
				t.Fatal("无效类型不应进入交互或修改仓库")
			}
		})
	}
}
