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

func TestGitSubmitCommand(t *testing.T) {
	for _, mode := range []string{"hotfix_all", "hotfix_multi", "hotfix_staged", "hotfix_message_prompt", "feature_all", "feature_multi", "feature_staged", "feature_clean"} {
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
				if mode == "hotfix_message_prompt" {
					args, input = []string{"git", "submit"}, "1\nfix: selected changes\n"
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
			if strings.Contains(prompts, "选择提交范围") != (!staged && mode != "feature_clean") || strings.Contains(prompts, "提交说明") != (mode == "hotfix_message_prompt") {
				t.Fatalf("只在需要时选择文件或输入说明: %s", prompts)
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
}
