package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"dexo/internal/client/model"

	"gorm.io/gorm"
)

func TestManagerUseProjectCredential(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	first := model.Credential{Name: "personal", Platform: model.PlatformGitHub, Username: "alice", Token: "private-token-first"}
	second := model.Credential{Name: "work", Platform: model.PlatformGitLab, Username: "bob", Token: "private-token-second"}
	for _, credential := range []*model.Credential{&first, &second} {
		if err := storage.Create(ctx, credential); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	manager := NewManager(storage, slog.New(slog.NewJSONHandler(&logs, nil)))
	manager.platforms = nil // 本地绑定不应请求平台验证。
	project := t.TempDir()
	if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: " personal "}); err != nil {
		t.Fatal(err)
	}
	initial, err := gorm.G[model.ProjectCredential](storage.db).Where("project_dir = ?", project).Take(ctx)
	if err != nil || initial.CredentialID != first.ID || initial.CreatedAt.IsZero() || initial.UpdatedAt.IsZero() {
		t.Fatalf("绑定应引用已有凭据 ID: %+v / %v", initial, err)
	}
	for _, name := range []string{"personal", "work", "work"} {
		if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: name}); err != nil {
			t.Fatal(err)
		}
	}
	bindings, err := gorm.G[model.ProjectCredential](storage.db).Where("project_dir = ?", project).Find(ctx)
	if err != nil || len(bindings) != 1 || bindings[0].CredentialID != second.ID || !bindings[0].CreatedAt.Equal(initial.CreatedAt) {
		t.Fatalf("切换或重复绑定只应保留同一项目的一条记录: %+v / %v", bindings, err)
	}
	otherProject := t.TempDir()
	if err := manager.Use(ctx, UseDTO{ProjectDir: otherProject, CredentialName: "personal"}); err != nil {
		t.Fatal(err)
	}
	binding, err := gorm.G[model.ProjectCredential](storage.db).Where("project_dir = ?", otherProject).Take(ctx)
	if err != nil || binding.CredentialID != first.ID {
		t.Fatal("不同项目应独立绑定")
	}
	if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: "missing"}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("不存在的凭据应返回准确错误: %v", err)
	}
	binding, err = gorm.G[model.ProjectCredential](storage.db).Where("project_dir = ?", project).Take(ctx)
	if err != nil || binding.CredentialID != second.ID {
		t.Fatal("失败时应保留原绑定")
	}
	for _, credential := range []model.Credential{first, second} {
		saved, err := storage.GetByName(ctx, credential.Name)
		if err != nil || saved.Token != credential.Token {
			t.Fatal("绑定不能修改凭据 Token")
		}
		if strings.Contains(logs.String(), credential.Token) {
			t.Fatal("绑定日志不能输出 Token")
		}
	}
	if !strings.Contains(logs.String(), `"project_dir":`) || !strings.Contains(logs.String(), `"credential":"work"`) {
		t.Fatal("日志应记录项目和凭据名称")
	}
}

func TestManagerUseInvalidInputAndCancellation(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	for _, input := range []UseDTO{
		{ProjectDir: t.TempDir(), CredentialName: " "},
		{ProjectDir: "relative/project", CredentialName: "work"},
	} {
		if err := manager.Use(context.Background(), input); err == nil {
			t.Fatal("应拒绝空凭据名和相对项目目录")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.Use(ctx, UseDTO{ProjectDir: t.TempDir(), CredentialName: "work"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
	bindings, err := gorm.G[model.ProjectCredential](storage.db).Find(context.Background())
	if err != nil || len(bindings) != 0 {
		t.Fatal("无效输入或取消不能创建绑定")
	}
}

func TestDeletedCredentialIsNotReplacedBySameName(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	original := model.Credential{Name: "work", Platform: model.PlatformGitHub, Token: "old-token"}
	if err := storage.Create(ctx, &original); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(storage, newTestLogger())
	project := filepath.Join(t.TempDir(), "project")
	if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: "work"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	replacement := model.Credential{Name: "work", Platform: model.PlatformGitLab, Token: "new-token"}
	if err := storage.Create(ctx, &replacement); err != nil {
		t.Fatal(err)
	}
	bindings, err := gorm.G[model.ProjectCredential](storage.db).Where("project_dir = ?", project).Find(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) > 0 && bindings[0].CredentialID == replacement.ID {
		t.Fatal("删除后新增的同名凭据不能自动接管项目绑定")
	}
}

func TestResolveProjectCredential(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	ctx := context.Background()
	project := t.TempDir()
	if _, err := storage.GetProjectCredential(ctx, project); err == nil || !strings.Contains(err.Error(), "dexo auth use") {
		t.Fatalf("未绑定时应提示选择项目凭据: %v", err)
	}
	credential := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "old-token"}
	if err := storage.Create(ctx, &credential); err != nil {
		t.Fatal(err)
	}
	if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: "work"}); err != nil {
		t.Fatal(err)
	}
	credential.Token = "updated-token"
	if err := storage.Update(ctx, &credential); err != nil {
		t.Fatal(err)
	}
	bound, err := storage.GetProjectCredential(ctx, project)
	if err != nil || bound.ID != credential.ID || bound.Token != "updated-token" {
		t.Fatalf("每次读取应使用最新保存的 Token: %+v / %v", bound, err)
	}
	if err := manager.Delete(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.GetProjectCredential(ctx, project); err == nil || !strings.Contains(err.Error(), "dexo auth use") {
		t.Fatalf("绑定凭据被删除时应提示重新绑定: %v", err)
	}
	replacement := model.Credential{Name: "work", Platform: model.PlatformGitLab, Token: "replacement-token"}
	if err := storage.Create(ctx, &replacement); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.GetProjectCredential(ctx, project); err == nil || !strings.Contains(err.Error(), "dexo auth use") {
		t.Fatal("同名新凭据不能自动接管旧绑定")
	}
	if err := manager.Use(ctx, UseDTO{ProjectDir: project, CredentialName: "work"}); err != nil {
		t.Fatal(err)
	}
	bound, err = storage.GetProjectCredential(ctx, project)
	if err != nil || bound.ID != replacement.ID {
		t.Fatal("显式重新绑定后应使用新凭据")
	}
}
