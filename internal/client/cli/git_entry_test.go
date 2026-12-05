package cli

import (
	"errors"
	"strings"
	"testing"

	gitapp "dexo/internal/client/app/git"
)

func TestGitRejectsIndependentHotfixCommand(t *testing.T) {
	for _, args := range [][]string{{"git", "hotfix"}, {"git", "hotfix", "start", "fix"}, {"git", "hotfix", "finish"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			local, remote := newCLIStartRepository(t, "dev")
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			output, prompts, err := executeGitConfigCommand(t, args, "")
			if err == nil || !strings.Contains(err.Error(), "hotfix") || output != "" || prompts != "" {
				t.Fatalf("独立 hotfix 命令应已移除，且不进入交互: %s / %s / %v", output, prompts, err)
			}
			if cliTestGit(t, remote, "show-ref") != before || cliTestGit(t, local, "branch", "--show-current") != "dev" {
				t.Fatal("无效命令不能修改仓库")
			}
		})
	}
}

func TestGitFinishRejectsUnrecognizedPrefix(t *testing.T) {
	for _, branch := range []string{"feature/login", "fix/login", "other/hotfix/login", "feat-like", "hotfix-like"} {
		t.Run(branch, func(t *testing.T) {
			local, remote := newCLIStartRepository(t, "dev")
			cliTestGit(t, local, "switch", "-c", branch)
			before := cliTestGit(t, remote, "show-ref")
			t.Chdir(local)
			output, prompts, err := executeGitConfigCommand(t, []string{"git", "finish"}, "")
			if !errors.Is(err, gitapp.ErrUnsupportedTaskType) || output != "" || prompts != "" {
				t.Fatalf("只应识别 feat/ 和 hotfix/ 前缀，并在交互前拒绝其他分支: %s / %s / %v", output, prompts, err)
			}
			if cliTestGit(t, remote, "show-ref") != before || cliTestGit(t, local, "branch", "--show-current") != branch {
				t.Fatal("不支持的分支不能修改仓库")
			}
		})
	}
}
