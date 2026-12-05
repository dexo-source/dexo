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
)

func TestInitProjectConfigCreatesDefault(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir := t.TempDir()
	cliTestGit(t, dir, "init", "--initial-branch=main")
	cliTestGit(t, dir, "remote", "add", "origin", "https://github.com/acme/demo.git")
	var output, prompts bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\n")))
	cmd.SetOut(&output)
	cmd.SetErr(&prompts)
	if err := initProjectConfig(cmd, dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil || cfg == nil || *cfg != config.Default() {
		t.Fatalf("应生成默认 Git 配置: %+v / %v", cfg, err)
	}
	if !strings.Contains(output.String(), "已生成项目配置") || !strings.Contains(prompts.String(), "选择 Git 工作流") {
		t.Fatal("应选择工作流后生成配置")
	}
	for _, title := range []string{"远端名称", "main 分支名称", "dev 分支名称"} {
		if strings.Contains(prompts.String(), title) {
			t.Fatalf("空仓库不应手动填写 %s", title)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != ".git" || entries[1].Name() != config.FileName {
		t.Fatalf("配置阶段只应生成 dexo.yaml: %v / %v", entries, err)
	}
}

func TestInitProjectConfigUsesDefaultsForExistingRepository(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir, _ := newCLIStartRepository(t, "prod")
	cliTestGit(t, dir, "branch", "dev0")
	cliTestGit(t, dir, "remote", "rename", "origin", "upstream")
	before := cliTestGit(t, dir, "show-ref")
	var prompts bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(&prompts)
	if err := initProjectConfig(cmd, dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	want := config.Default()
	if err != nil || cfg == nil || *cfg != want {
		t.Fatalf("存量项目也应生成默认远端和分支，由用户手动配置: %+v / %v", cfg, err)
	}
	if strings.Contains(prompts.String(), "选择远端") {
		t.Fatal("不应询问或识别远端，默认使用 origin")
	}
	for _, title := range []string{"选择主干分支", "选择开发分支", "开发分支名称"} {
		if strings.Contains(prompts.String(), title) {
			t.Fatalf("分支通过配置文件指定，不应询问 %s", title)
		}
	}
	if cliTestGit(t, dir, "show-ref") != before {
		t.Fatal("配置阶段不能创建或改写分支")
	}
}

func TestInitProjectConfigKeepsOriginWithMultipleRemotes(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir, _ := newCLIStartRepository(t, "main")
	cliTestGit(t, dir, "remote", "add", "backup", "https://github.com/acme/backup.git")
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	before := cliTestGit(t, dir, "show-ref")
	if err := initProjectConfig(cmd, dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(dir)
	if err != nil || cfg.Git.Remote != "origin" || cfg.Git.Branches.Main != "main" || cfg.Git.Branches.Dev != "dev" {
		t.Fatalf("多个远端时也应使用默认配置: %+v / %v", cfg, err)
	}
	if cliTestGit(t, dir, "show-ref") != before {
		t.Fatal("配置阶段不应创建或修改分支")
	}
}

func TestInitProjectConfigKeepsExisting(t *testing.T) {
	for _, tc := range []struct {
		name, contents string
		valid          bool
	}{
		{name: "custom", valid: true, contents: "# project settings\ngit:\n  workflow: local-feature\n  remote: upstream\n  branches:\n    main: prod\n    dev: dev0\n"},
		{name: "invalid_yaml", contents: "git: [\n"},
		{name: "invalid_fields", contents: "git:\n  remote: ''\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, config.FileName)
			if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
				t.Fatal(err)
			}
			var output, prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetOut(&output)
			cmd.SetErr(&prompts)
			err := initProjectConfig(cmd, dir)
			if tc.valid {
				if err != nil || !strings.Contains(output.String(), "已复用项目配置") {
					t.Fatalf("应复用有效配置: %v / %s", err, output.String())
				}
			} else if err == nil || !strings.Contains(err.Error(), "原文件已保留") || output.Len() != 0 {
				t.Fatalf("无效配置应保留并报错: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tc.contents {
				t.Fatal("不能覆盖或格式化已有配置")
			}
			if prompts.Len() != 0 {
				t.Fatal("已有配置时不应进入工作流选择")
			}
		})
	}
}

func TestInitProjectConfigCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	var output bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	if err := initProjectConfig(cmd, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || output.Len() != 0 {
		t.Fatal("取消后不能生成配置或显示菜单")
	}
}

func TestInitProjectConfigAllowsMissingRemote(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir := t.TempDir()
	cliTestGit(t, dir, "init", "--initial-branch=main")
	var output, prompts bytes.Buffer
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader("1\n"))
	cmd.SetOut(&output)
	cmd.SetErr(&prompts)
	if err := initProjectConfig(cmd, dir); err != nil {
		t.Fatalf("无远端的本地仓库也应允许生成配置: %v", err)
	}
	cfg, err := config.Load(dir)
	if err != nil || cfg == nil || *cfg != config.Default() {
		t.Fatalf("应使用默认 origin/main/dev: %+v / %v", cfg, err)
	}
	if strings.Contains(prompts.String(), "选择远端") {
		t.Fatal("不应询问远端")
	}
	if got := cliTestGit(t, dir, "remote"); got != "" {
		t.Fatalf("生成配置不应自动添加实际远端: %s", got)
	}
}
