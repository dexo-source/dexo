package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	gitapp "dexo/internal/client/app/git"
)

func TestPromptSubmitFiles(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        []string
	}{
		{name: "all", input: "1\n", want: []string{"one.txt", "two.txt", "three.txt"}},
		{name: "multiple", input: "2\n1\n3\n0\n", want: []string{"one.txt", "three.txt"}},
		{name: "requires_selection", input: "2\n0\n2\n0\n", want: []string{"two.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			cmd := NewGitSubmitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			var prompts bytes.Buffer
			cmd.SetErr(&prompts)
			files, err := promptSubmitFiles(cmd, []string{"one.txt", "two.txt", "three.txt"})
			if err != nil || !slices.Equal(files, tc.want) {
				t.Fatalf("应返回用户选择的文件: %q / %v / %s", files, err, prompts.String())
			}
			if tc.name == "requires_selection" && !strings.Contains(prompts.String(), "请至少选择一个文件") {
				t.Fatal("空选择不能继续提交")
			}
		})
	}
}

func TestPromptSubmitMessage(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		hotfix            bool
	}{
		{name: "feature_default", input: "\n  新增登录功能  \n\n\n", want: "feat: 新增登录功能"},
		{name: "hotfix_default", hotfix: true, input: "\n修复登录超时\n\n\n", want: "fix: 修复登录超时"},
		{name: "choose_docs", input: "3\n更新说明\n\n\n", want: "docs: 更新说明"},
		{name: "hotfix_can_choose_type", hotfix: true, input: "7\n补充修复测试\n\n\n", want: "test: 补充修复测试"},
		{name: "body_only", input: "\n新增登录\n说明修改原因\n\n", want: "feat: 新增登录\n\n说明修改原因"},
		{name: "footer_only", hotfix: true, input: "\n修复登录\n\nCloses #123\n", want: "fix: 修复登录\n\nCloses #123"},
		{name: "body_and_footer", input: "\n调整接口\n说明修改原因\nBREAKING CHANGE: 调整请求参数\n", want: "feat: 调整接口\n\n说明修改原因\n\nBREAKING CHANGE: 调整请求参数"},
		{name: "blank_header_rejected", input: "\n   \n补充描述\n\n\n", want: "feat: 补充描述"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			cmd := NewGitSubmitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			var prompts bytes.Buffer
			cmd.SetErr(&prompts)
			message, err := promptSubmitMessage(cmd, tc.hotfix)
			if err != nil || message != tc.want {
				t.Fatalf("应正确拼接必填 Header 和非空 Body/Footer: %q / %v / %s", message, err, prompts.String())
			}
			if tc.name == "blank_header_rejected" && !strings.Contains(prompts.String(), "提交说明不能为空") {
				t.Fatal("Header 为空时必须要求重新输入")
			}
			previous := -1
			for _, title := range []string{"选择提交类型", "Header 提交说明", "Body（可选）", "Footer（可选）"} {
				position := strings.Index(prompts.String(), title)
				if position <= previous {
					t.Fatalf("应分步展示消息字段: %s", prompts.String())
				}
				previous = position
			}
		})
	}
}

func TestGitSubmitCommand(t *testing.T) {
	for _, mode := range []string{"hotfix_all", "hotfix_multi", "hotfix_staged", "hotfix_message_prompt", "feature_all", "feature_multi", "feature_staged", "feature_message_prompt", "feature_clean"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			local, remote := newCLIStartRepository(t, "dev")
			cliCommitFile(t, local, "README.md", "initial\n")
			cliTestGit(t, local, "push", "origin", "dev")
			remoteBefore := cliTestGit(t, remote, "show-ref")
			branch := "feat/login"
			hotfix := strings.HasPrefix(mode, "hotfix")
			if hotfix {
				branch = "hotfix/login"
			}
			cliTestGit(t, local, "switch", "-c", branch)
			if err := os.WriteFile(filepath.Join(local, "selected.txt"), []byte("selected\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"git", "submit", "-m", "fix: selected changes"}
			input := "1\n"
			multi := strings.HasSuffix(mode, "multi")
			staged := strings.HasSuffix(mode, "staged")
			messagePrompt := strings.HasSuffix(mode, "message_prompt")
			if mode == "feature_clean" {
				cliTestGit(t, local, "add", "selected.txt")
				cliTestGit(t, local, "commit", "-m", "existing feature commit")
				args, input = []string{"git", "submit"}, ""
			} else {
				if err := os.WriteFile(filepath.Join(local, "README.md"), []byte("remaining\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if multi {
					input = "2\n2\n0\n"
				}
				if staged {
					cliTestGit(t, local, "add", "selected.txt")
					input = ""
				}
				if messagePrompt {
					args, input = []string{"git", "submit"}, "1\n\nselected changes\n\n\n"
				}
			}
			t.Chdir(local)
			output, prompts, err := executeGitConfigCommand(t, args, input)
			if err != nil {
				t.Fatalf("Submit 应成功: %s / %s / %v", output, prompts, err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != branch || cliTestGit(t, local, "show", "HEAD:selected.txt") != "selected" {
				t.Fatal("应提交所选修改并留在原任务分支")
			}
			if strings.Contains(prompts, "选择提交范围") != (!staged && mode != "feature_clean") || strings.Contains(prompts, "提交说明") != messagePrompt || strings.Contains(prompts, "选择提交类型") != messagePrompt {
				t.Fatalf("只在需要时选择文件或输入说明: %s", prompts)
			}
			if mode != "feature_clean" {
				wantMessage := "fix: selected changes"
				if messagePrompt && !hotfix {
					wantMessage = "feat: selected changes"
				}
				if message := cliTestGit(t, local, "log", "-1", "--format=%B"); message != wantMessage {
					t.Fatalf("应保存完整规范消息，-m 不应重复拼接前缀: %q", message)
				}
			}
			wantCommittedReadme := "remaining"
			if multi || staged || mode == "feature_clean" {
				wantCommittedReadme = "initial"
			}
			if cliTestGit(t, local, "show", "HEAD:README.md") != wantCommittedReadme {
				t.Fatal("不能将未选中的 README 修改混入提交")
			}
			if hotfix {
				if cliTestGit(t, remote, "show-ref") != remoteBefore || !strings.Contains(output, "本地修复分支") {
					t.Fatal("hotfix 只能创建本地提交")
				}
			} else if cliTestGit(t, remote, "rev-parse", "dev") != cliTestGit(t, local, "rev-parse", branch) || !strings.Contains(output, "已集成并推送到 origin/dev") {
				t.Fatal("feature 应将所选修改集成并推送到 dev")
			}
			if multi || staged {
				data, err := os.ReadFile(filepath.Join(local, "README.md"))
				if err != nil || string(data) != "remaining\n" || cliTestGit(t, local, "stash", "list") != "" {
					t.Fatal("应保留或恢复未选中的修改，并清理本次临时 stash")
				}
			}
		})
	}
}

func TestGitSubmitSavesFullCommitMessage(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "interactive", true: "message_flag"}[explicit], func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			local, remote := newCLIStartRepository(t, "dev")
			cliTestGit(t, local, "switch", "-c", "hotfix/login")
			if err := os.WriteFile(filepath.Join(local, "fix.txt"), []byte("repair\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cliTestGit(t, local, "add", "fix.txt")
			before := cliTestGit(t, remote, "show-ref")
			args := []string{"git", "submit"}
			input := "\n修复登录\n调整重试逻辑\nCloses #123\n"
			want := "fix: 修复登录\n\n调整重试逻辑\n\nCloses #123"
			if explicit {
				want = "fix(auth)!: 修复登录\n\n第一行正文\n第二行正文\n\nBREAKING CHANGE: 调整返回结构\nCloses #123"
				args, input = append(args, "-m", want), ""
			}
			t.Chdir(local)
			_, prompts, err := executeGitConfigCommand(t, args, input)
			if err != nil || cliTestGit(t, local, "log", "-1", "--format=%B") != want {
				t.Fatalf("应保存完整提交消息: %v / %s", err, prompts)
			}
			if strings.Contains(prompts, "选择提交类型") == explicit || cliTestGit(t, remote, "show-ref") != before {
				t.Fatal("-m 应跳过消息交互，hotfix 提交不应影响远端")
			}
		})
	}
}

func TestGitSubmitPushFailureShowsRecovery(t *testing.T) {
	t.Setenv("TERM", "dumb")
	local, remote := newCLIStartRepository(t, "dev")
	cliCommitFile(t, local, "README.md", "initial\n")
	cliTestGit(t, local, "push", "origin", "dev")
	cliTestGit(t, local, "switch", "-c", "feat/login")
	for file, content := range map[string]string{"README.md": "remaining\n", "selected.txt": "selected\n"} {
		if err := os.WriteFile(filepath.Join(local, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cliWriteGitHook(t, remote, "pre-receive", "exit 1")
	t.Chdir(local)
	output, diagnostics, err := executeGitConfigCommand(t, []string{"git", "submit", "-m", "feat: partial progress"}, "2\n2\n0\n")
	if err == nil || output != "" || !strings.Contains(diagnostics, "本地提交已保留") || !strings.Contains(diagnostics, "git stash apply") || !strings.Contains(diagnostics, "推送 origin/dev：未完成") {
		t.Fatalf("失败时应报告本地提交、推送状态和剩余修改的恢复方式: %s / %s / %v", output, diagnostics, err)
	}
}

func TestGitSubmitConflictHintsDoNotSuggestContinue(t *testing.T) {
	var output bytes.Buffer
	cmd := NewRootCommand()
	cmd.SetErr(&output)
	conflict := &gitapp.ConflictError{Operation: "stash apply", Files: []string{"README.md"}}
	result := &gitapp.SubmitResult{Type: gitapp.TaskTypeFeature, Branch: "feat/login", StashID: "saved-changes", Pushes: []gitapp.PushResult{{Remote: "origin", Branch: "dev", Pushed: true}}}
	if err := errors.Join(printGitSubmitFailure(cmd, result, conflict), printGitConflict(cmd, conflict)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "不要重复应用") || !strings.Contains(output.String(), "README.md") || strings.Contains(output.String(), "--continue") {
		t.Fatalf("stash 冲突应提示手动处理，不能建议不存在的 continue 命令: %s", output.String())
	}
}

func TestGitSubmitCanceledBeforeInteraction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	cmd := NewGitSubmitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	if err := cmd.RunE(cmd, nil); !errors.Is(err, context.Canceled) || output.Len() != 0 {
		t.Fatalf("取消后不应进入交互或修改仓库: %v / %s", err, output.String())
	}
	if message, err := promptSubmitMessage(cmd, true); !errors.Is(err, context.Canceled) || message != "" || output.Len() != 0 {
		t.Fatalf("取消后不应进入提交消息表单: %q / %v", message, err)
	}
}
