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

	"dexo/internal/client/app/auth"
	"dexo/internal/client/config"
	"dexo/internal/client/database/migrations"
	"dexo/internal/client/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

func TestFinishClonedInitProject(t *testing.T) {
	for _, existingConfig := range []bool{false, true} {
		t.Run(map[bool]string{false: "generate_config", true: "configured_dev_branch"}[existingConfig], func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			root := t.TempDir()
			sourceDir := filepath.Join(root, "source")
			projectDir := filepath.Join(root, "project")
			cliTestGit(t, root, "init", "--initial-branch=prod", sourceDir)
			cliTestGit(t, sourceDir, "config", "user.name", "Dexo Test")
			cliTestGit(t, sourceDir, "config", "user.email", "dexo@example.invalid")
			cliTestGit(t, sourceDir, "commit", "--allow-empty", "-m", "existing history")
			if existingConfig {
				cfg := config.Default()
				cfg.Git.Branches.Main = "prod"
				cfg.Git.Branches.Dev = "dev0"
				if err := config.Create(sourceDir, cfg); err != nil {
					t.Fatal(err)
				}
				cliTestGit(t, sourceDir, "add", "dexo.yaml")
				cliTestGit(t, sourceDir, "commit", "-m", "configure dexo")
				cliTestGit(t, sourceDir, "switch", "-c", "dev0")
				cliTestGit(t, sourceDir, "commit", "--allow-empty", "-m", "development changes")
				cliTestGit(t, sourceDir, "switch", "prod")
			}
			cliTestGit(t, root, "clone", sourceDir, projectDir)
			beforeRefs := cliTestGit(t, sourceDir, "show-ref")
			mainHead := cliTestGit(t, projectDir, "rev-parse", "prod")
			// 从符号链接进入时，也应绑定到网络操作使用的真实项目路径。
			linkedDir := filepath.Join(root, "linked-project")
			if err := os.Symlink(projectDir, linkedDir); err != nil {
				t.Fatal(err)
			}
			db, err := gorm.Open(sqlite.New(sqlite.Config{DriverName: "sqlite", DSN: filepath.Join(root, "credentials.db")}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sqlDB.Close() })
			if err := migrations.Run(db); err != nil {
				t.Fatal(err)
			}
			storage := auth.NewStorage(db)
			credential := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "selected-secret"}
			if err := storage.Create(context.Background(), &credential); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			log := slog.New(slog.NewTextHandler(&output, nil))
			cmd := NewInitCommand(log)
			cmd.SetContext(context.Background())
			cmd.SetIn(strings.NewReader("1\n"))
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			if err := finishClonedInitProject(cmd, log, auth.NewManager(storage, log), credential.Name, linkedDir); err != nil {
				t.Fatal(err)
			}
			canonical, err := filepath.EvalSymlinks(projectDir)
			if err != nil {
				t.Fatal(err)
			}
			bound, err := storage.GetProjectCredential(context.Background(), canonical)
			if err != nil || bound.ID != credential.ID {
				t.Fatalf("克隆后应绑定所选凭据: %+v / %v", bound, err)
			}
			if existingConfig {
				cfg, err := config.Load(projectDir)
				if err != nil || cfg.Git.Branches.Main != "prod" || cfg.Git.Branches.Dev != "dev0" {
					t.Fatalf("不能覆盖已有配置: %+v / %v", cfg, err)
				}
				if cliTestGit(t, projectDir, "branch", "--show-current") != "dev0" || cliTestGit(t, projectDir, "rev-parse", "dev0@{upstream}") != cliTestGit(t, sourceDir, "rev-parse", "dev0") || cliTestGit(t, projectDir, "config", "branch.dev0.remote") != "origin" {
					t.Fatal("应按配置创建开发分支、设置上游并切换")
				}
				if !strings.Contains(output.String(), "当前分支：dev0") {
					t.Fatal("应显示实际开发分支")
				}
			} else {
				if _, err := os.Stat(filepath.Join(projectDir, config.FileName)); err != nil {
					t.Fatal("未接入的项目也应生成配置", err)
				}
				cfg, err := config.Load(projectDir)
				if err != nil || *cfg != config.Default() {
					t.Fatalf("应生成默认配置供用户手动对齐: %+v / %v", cfg, err)
				}
				if !strings.Contains(output.String(), "手动对齐") || !strings.Contains(output.String(), "接入文档") || strings.Contains(output.String(), "项目初始化完成") || cliTestGit(t, projectDir, "branch", "--show-current") != "prod" {
					t.Fatal("生成配置后应保留当前分支并提示阅读文档手动对齐")
				}
			}
			wantStatus := "?? dexo.yaml"
			if existingConfig {
				wantStatus = ""
			}
			if cliTestGit(t, sourceDir, "show-ref") != beforeRefs || cliTestGit(t, projectDir, "rev-parse", "prod") != mainHead || cliTestGit(t, projectDir, "status", "--porcelain") != wantStatus {
				t.Fatal("不能修改远端或主分支提交，只能在缺少配置时生成 dexo.yaml")
			}
			if strings.Contains(output.String(), credential.Token) || strings.Contains(output.String(), "选择 Git 工作流") == existingConfig {
				t.Fatalf("不能输出 Token，且仅在缺少配置时显示工作流选择: %s", output.String())
			}
		})
	}
}

func TestFinishNewInitProject(t *testing.T) {
	for _, rejectDev := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "dev_push_failure"}[rejectDev], func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			root := t.TempDir()
			remote, local := filepath.Join(root, "remote.git"), filepath.Join(root, "local")
			cliTestGit(t, root, "init", "--bare", "--initial-branch=master", remote)
			cliTestGit(t, root, "clone", remote, local)
			cliTestGit(t, local, "config", "user.name", "Dexo Test")
			cliTestGit(t, local, "config", "user.email", "dexo@example.invalid")
			if rejectDev {
				hook := "#!/bin/sh\nwhile read old new ref; do\n[ \"$ref\" = refs/heads/dev ] && exit 1\ndone\nexit 0\n"
				if err := os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte(hook), 0700); err != nil {
					t.Fatal(err)
				}
			}
			db, err := gorm.Open(sqlite.New(sqlite.Config{DriverName: "sqlite", DSN: filepath.Join(root, "credentials.db")}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sqlDB.Close() })
			if err := migrations.Run(db); err != nil {
				t.Fatal(err)
			}
			storage := auth.NewStorage(db)
			credential := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "selected-secret"}
			if err := storage.Create(context.Background(), &credential); err != nil {
				t.Fatal(err)
			}
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			manager := auth.NewManager(storage, log)
			cmd := NewInitCommand(log)
			cmd.SetContext(context.Background())
			cmd.SetIn(strings.NewReader("1\n"))
			var output, diagnostics bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&diagnostics)
			err = finishNewInitProject(cmd, log, manager, credential.Name, local)
			if rejectDev {
				if err == nil || !strings.Contains(diagnostics.String(), "已完成：提交项目配置 → 推送主干分支并设置上游 → 创建并切换开发分支") || !strings.Contains(diagnostics.String(), "已保留") || strings.Contains(output.String(), "项目初始化完成") {
					t.Fatalf("失败时应保留并报告准确现场: %v / %s / %s", err, output.String(), diagnostics.String())
				}
			} else if err != nil || !strings.Contains(output.String(), "当前分支：dev") {
				t.Fatalf("CLI 应完成初始化并报告当前分支: %v / %s", err, output.String())
			}
			canonical, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			bound, err := storage.GetProjectCredential(context.Background(), canonical)
			if err != nil || bound.ID != credential.ID {
				t.Fatalf("新项目应自动绑定所选凭据: %+v / %v", bound, err)
			}
			if cliTestGit(t, local, "branch", "--show-current") != "dev" || cliTestGit(t, remote, "ls-tree", "--name-only", "main") != "dexo.yaml" {
				t.Fatal("CLI 应实际完成 main 首次提交并切换到 dev")
			}
			if strings.Contains(output.String()+diagnostics.String(), credential.Token) {
				t.Fatal("输出不能包含 Token")
			}
		})
	}
}
