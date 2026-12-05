package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    Config
	}{
		{name: "empty", want: Default()},
		{name: "comments", content: "# project configuration\n", want: Default()},
		{name: "empty_mapping", content: "{}\n", want: Default()},
		{name: "null", content: "git: null\n", want: Default()},
		{name: "partial", content: "git:\n  branches:\n    dev: develop\n", want: Config{Git: GitConfig{
			Workflow: "local-feature", Remote: "origin", Branches: BranchesConfig{Main: "main", Dev: "develop"},
		}}},
		{name: "full", content: "git:\n  workflow: local-feature\n  remote: upstream\n  branches:\n    main: trunk\n    dev: develop\n", want: Config{Git: GitConfig{
			Workflow: "local-feature", Remote: "upstream", Branches: BranchesConfig{Main: "trunk", Dev: "develop"},
		}}},
		{name: "workflow_name", content: "git:\n  workflow: git-flow\n", want: Config{Git: GitConfig{
			Workflow: "git-flow", Remote: "origin", Branches: BranchesConfig{Main: "main", Dev: "dev"},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, FileName)
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if *cfg != tc.want {
				t.Fatalf("配置不符: got %+v, want %+v", *cfg, tc.want)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tc.content {
				t.Fatal("读取配置不能修改原文件")
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	dir := t.TempDir()
	first, err := Load(dir)
	if err != nil || first == nil || *first != Default() {
		t.Fatalf("缺少文件时应使用默认配置: %+v, %v", first, err)
	}
	first.Git.Remote = "modified"
	second, err := Load(dir)
	if err != nil || second == nil || *second != Default() {
		t.Fatalf("多次读取应返回独立的配置: %+v, %v", second, err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatal("读取默认值不应自动创建配置文件")
	}
}

func TestLoadInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		message string
	}{
		{name: "syntax", content: "git: [\n", message: "解析配置文件"},
		{name: "type", content: "git:\n  branches: []\n", message: "解析配置文件"},
		{name: "unknown_root", content: "gti: {}\n", message: "gti"},
		{name: "unknown_field", content: "git:\n  remtoe: upstream\n", message: "remtoe"},
		{name: "unknown_branch", content: "git:\n  branches:\n    mian: trunk\n", message: "mian"},
		{name: "duplicate", content: "git:\n  remote: origin\n  remote: upstream\n", message: "解析配置文件"},
		{name: "multiple_documents", content: "git: {}\n---\ngit: {}\n", message: "只能包含一个 YAML 文档"},
		{name: "malformed_trailing_document", content: "git: {}\n---\n[\n", message: "解析配置文件"},
		{name: "empty_workflow", content: "git:\n  workflow: ''\n", message: "git.workflow 不能为空"},
		{name: "empty_remote", content: "git:\n  remote: '  '\n", message: "git.remote 不能为空"},
		{name: "empty_main", content: "git:\n  branches:\n    main: ''\n", message: "git.branches.main 不能为空"},
		{name: "empty_dev", content: "git:\n  branches:\n    dev: ''\n", message: "git.branches.dev 不能为空"},
		{name: "same_branches", content: "git:\n  branches:\n    main: trunk\n    dev: trunk\n", message: "不能相同"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, FileName)
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(dir)
			if cfg != nil || err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("无效配置应返回文件路径和具体错误，而不是默认值: %+v, %v", cfg, err)
			}
		})
	}
}

func TestLoadReadError(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, FileName), 0700); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(dir); cfg != nil || err == nil || !strings.Contains(err.Error(), "读取配置文件") {
		t.Fatalf("文件存在但无法读取时不能静默使用默认值: %+v, %v", cfg, err)
	}
}

func TestCreate(t *testing.T) {
	dir := t.TempDir()
	cfg := Default()
	cfg.Git.Remote = "upstream"
	cfg.Git.Branches.Main = "trunk"
	cfg.Git.Branches.Dev = "develop"
	if err := Create(dir, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(dir)
	if err != nil || saved == nil || *saved != cfg {
		t.Fatalf("生成的配置应能被现有读取逻辑使用: %+v, %v", saved, err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := Create(dir, Default()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("已有配置时应拒绝覆盖: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || string(after) != string(before) {
		t.Fatal("再次创建不能截断或修改已有配置")
	}
}

func TestCreateInvalidConfigDoesNotCreateFile(t *testing.T) {
	dir := t.TempDir()
	cfg := Default()
	cfg.Git.Branches.Dev = cfg.Git.Branches.Main
	if err := Create(dir, cfg); err == nil {
		t.Fatal("无效配置不应写入文件")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("校验失败时不应留下配置文件")
	}
}

func TestCreateDoesNotFollowExistingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "missing.yaml")
	if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
		t.Skipf("当前环境无法创建符号链接: %v", err)
	}
	if err := Create(dir, Default()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("悬空符号链接也是已有文件，不能覆盖: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("不能跟随链接创建或修改其他文件")
	}
}

func TestConcurrentCreateDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	first, second := Default(), Default()
	first.Git.Remote = "first"
	second.Git.Remote = "second"
	type result struct {
		cfg Config
		err error
	}
	results := make(chan result, 2)
	for _, cfg := range []Config{first, second} {
		go func() { results <- result{cfg: cfg, err: Create(dir, cfg)} }()
	}
	var savedConfig Config
	successes := 0
	for range 2 {
		r := <-results
		if r.err == nil {
			savedConfig = r.cfg
			successes++
		} else if !errors.Is(r.err, os.ErrExist) {
			t.Fatal(r.err)
		}
	}
	saved, err := Load(dir)
	if successes != 1 || err != nil || saved == nil || *saved != savedConfig {
		t.Fatalf("并发初始化只能有一个成功，且不能覆盖其配置: %d / %+v / %v", successes, saved, err)
	}
}
