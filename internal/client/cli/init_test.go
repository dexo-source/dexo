package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"dexo/internal/client/config"

	"dexo/internal/client/model"
)

func TestPromptInitCredential(t *testing.T) {
	credentials := []model.Credential{
		{Name: "personal", Platform: model.PlatformGitHub, Username: "alice"},
		{Name: "work", Platform: model.PlatformGitLab, Username: "bob"},
	}
	for _, tc := range []struct {
		name, input string
		index       int
	}{
		{name: "github", input: "1\n", index: 0},
		{name: "gitlab", input: "2\n", index: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			var output, prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(strings.NewReader(tc.input))
			cmd.SetOut(&output)
			cmd.SetErr(&prompts)
			selected, err := promptInitCredential(cmd, credentials)
			if err != nil {
				t.Fatal(err)
			}
			if selected != &credentials[tc.index] {
				t.Fatalf("应返回所选本地凭据: %+v", selected)
			}
			for _, label := range []string{"选择项目凭据", "personal（github / alice）", "work（gitlab / bob）"} {
				if !strings.Contains(prompts.String(), label) {
					t.Fatalf("菜单缺少 %q: %s", label, prompts.String())
				}
			}
			if output.Len() != 0 {
				t.Fatal("选择凭据不能输出初始化成功")
			}
		})
	}
}

func TestPromptInitCredentialEmpty(t *testing.T) {
	var output bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	selected, err := promptInitCredential(cmd, nil)
	if selected != nil || err == nil || !strings.Contains(err.Error(), "dexo auth add") {
		t.Fatalf("没有凭据时应提示先添加: %+v / %v", selected, err)
	}
	if output.Len() != 0 {
		t.Fatal("没有凭据时不应进入凭据菜单")
	}
}

func TestPromptInitCredentialCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	selected, err := promptInitCredential(cmd, []model.Credential{{Name: "work"}})
	if selected != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应停止选择: %+v / %v", selected, err)
	}
	if output.Len() != 0 {
		t.Fatal("取消后不应显示凭据菜单")
	}
}

func TestInitCommandRejectsNonemptyDirectory(t *testing.T) {
	for _, tc := range []struct {
		name            string
		directory, menu bool
	}{
		{name: "main.go"},
		{name: ".DS_Store"},
		{name: ".git", directory: true},
		{name: "src", directory: true},
		{name: "dexo.yaml", menu: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			dir := t.TempDir()
			path := filepath.Join(dir, tc.name)
			const original = "existing contents\n"
			var err error
			if tc.directory {
				err = os.Mkdir(path, 0700)
			} else {
				err = os.WriteFile(path, []byte(original), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
			var output, prompts bytes.Buffer
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			root := NewRootCommand()
			root.AddCommand(NewInitCommand(logger), NewAuthCommand(logger), NewGitCommand(logger))
			args, input := []string{"init"}, ""
			if tc.menu {
				args, input = []string{}, "3\n"
			}
			root.SetArgs(args)
			root.SetIn(strings.NewReader(input))
			root.SetOut(&output)
			root.SetErr(&prompts)
			err = root.ExecuteContext(context.Background())
			wantError := "不为空"
			if tc.name == ".git" {
				wantError = "仓库不可用"
			}
			if err == nil || !strings.Contains(err.Error(), wantError) {
				t.Fatalf("非空目录应拒绝初始化: %v", err)
			}
			if output.Len() != 0 || strings.Contains(prompts.String(), "选择项目初始化方式") {
				t.Fatal("应在初始化菜单前停止")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != tc.name {
				t.Fatalf("不能修改目录: %v / %v", entries, err)
			}
			if !tc.directory {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != original {
					t.Fatal("不能修改已有文件")
				}
			}
		})
	}
}

func TestInitCommandCanceled(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	if err := cmd.RunE(cmd, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后应在交互前停止: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || output.Len() != 0 {
		t.Fatal("取消后不应修改目录或输出菜单")
	}
}

func TestInitCommandParsing(t *testing.T) {
	for _, args := range [][]string{{"init", "--help"}, {"init", "extra"}, {"init", "--force"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			root := NewRootCommand()
			root.AddCommand(NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil))))
			root.SetArgs(args)
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			err := root.ExecuteContext(context.Background())
			if (args[len(args)-1] == "--help") != (err == nil) {
				t.Fatalf("命令解析不符: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatal("帮助或参数错误不应修改目录")
			}
		})
	}
}

func TestInitExistingLocalRepository(t *testing.T) {
	for _, menu := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "root_menu"}[menu], func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			dir, remote := newCLIStartRepository(t, "prod")
			cliTestGit(t, dir, "branch", "dev0")
			localBefore := cliTestGit(t, dir, "show-ref")
			remoteBefore := cliTestGit(t, remote, "show-ref")
			t.Chdir(dir)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			root := NewRootCommand()
			root.AddCommand(NewInitCommand(logger), NewAuthCommand(logger), NewGitCommand(logger))
			args, input := []string{"init"}, "1\n"
			if menu {
				args, input = []string{}, "3\n"+input
			}
			var output, prompts bytes.Buffer
			root.SetArgs(args)
			root.SetIn(iotest.OneByteReader(strings.NewReader(input)))
			root.SetOut(&output)
			root.SetErr(&prompts)
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(dir)
			if err != nil || *cfg != config.Default() {
				t.Fatalf("应直接接入本地仓库: %+v / %v", cfg, err)
			}
			if strings.Contains(prompts.String(), "选择项目初始化方式") || strings.Contains(prompts.String(), "选择项目凭据") {
				t.Fatal("已有本地仓库不应重新准备仓库或询问凭据")
			}
			if cliTestGit(t, dir, "show-ref") != localBefore || cliTestGit(t, remote, "show-ref") != remoteBefore {
				t.Fatal("不能修改本地或远端分支")
			}
			if !strings.Contains(output.String(), "项目初始化完成") {
				t.Fatal("应输出初始化完成")
			}
		})
	}
}

func TestInitExistingRepositorySubdirectory(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir, _ := newCLIStartRepository(t, "main")
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	if existing, err := existingInitRepository(cmd, nested); err != nil || existing {
		t.Fatalf("空子目录不能复用父目录仓库，应进入仓库准备流程: %v / %v", existing, err)
	}
	cliTestGit(t, nested, "init")
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("应允许在子目录初始化项目: %v", err)
	}
	if cfg, err := config.Load(nested); err != nil || *cfg != config.Default() {
		t.Fatalf("应在当前目录生成默认配置: %+v / %v", cfg, err)
	}
	if _, err := os.Stat(filepath.Join(dir, config.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("不能在父仓库根目录生成配置")
	}
}

func TestInitExistingWorktree(t *testing.T) {
	t.Setenv("TERM", "dumb")
	parent, _ := newCLIStartRepository(t, "main")
	worktree := filepath.Join(parent, "nested-worktree")
	cliTestGit(t, parent, "worktree", "add", "-b", "worktree-test", worktree)
	info, err := os.Stat(filepath.Join(worktree, ".git"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("worktree 的 .git 应为文件: %v", err)
	}
	t.Chdir(worktree)
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("应复用 .git 为文件的仓库: %v", err)
	}
	if cfg, err := config.Load(worktree); err != nil || *cfg != config.Default() {
		t.Fatalf("应在当前 worktree 生成配置: %+v / %v", cfg, err)
	}
	if _, err := os.Stat(filepath.Join(parent, config.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("不能在父仓库生成配置")
	}
}
