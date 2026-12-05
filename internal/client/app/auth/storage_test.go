package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"dexo/internal/client/database/migrations"
	"dexo/internal/client/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

func newTestStorage(t *testing.T) *Storage {
	t.Helper()
	database, err := gorm.Open(sqlite.New(sqlite.Config{
		DriverName: "sqlite",
		DSN:        filepath.Join(t.TempDir(), "dexo.db"),
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if err := migrations.Run(database); err != nil {
		t.Fatal(err)
	}
	return NewStorage(database)
}

func TestStorageCreateAndGetByName(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	credential := model.Credential{
		Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "test-token",
	}
	if err := storage.Create(ctx, &credential); err != nil {
		t.Fatal(err)
	}
	if credential.ID == 0 || credential.CreatedAt.IsZero() || credential.UpdatedAt.IsZero() {
		t.Fatal("新增成功应回填 ID 和时间")
	}
	saved, err := storage.GetByName(ctx, credential.Name)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID != credential.ID || saved.Name != credential.Name ||
		saved.Platform != credential.Platform || saved.Username != credential.Username ||
		saved.Token != credential.Token || !saved.CreatedAt.Equal(credential.CreatedAt) ||
		!saved.UpdatedAt.Equal(credential.UpdatedAt) {
		t.Fatal("查询结果与新增凭据不一致")
	}
	duplicate := model.Credential{
		Name: "work", Platform: model.PlatformGitLab, Username: "bob", Token: "replacement-token",
	}
	if err := storage.Create(ctx, &duplicate); err == nil {
		t.Fatal("同名凭据不应重复新增")
	}
	saved, err = storage.GetByName(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Token != credential.Token || saved.Platform != credential.Platform || saved.Username != credential.Username {
		t.Fatal("重复新增不应覆盖原有凭据")
	}
}

func TestStorageGetByNameNotFound(t *testing.T) {
	storage := newTestStorage(t)
	credential := model.Credential{Name: "work", Platform: model.PlatformGitHub, Token: "test-token"}
	if err := storage.Create(context.Background(), &credential); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"missing", "' OR 1=1 --"} {
		got, err := storage.GetByName(context.Background(), name)
		if got != nil || !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("名称 %q 应返回未找到错误，实际为 %v", name, err)
		}
	}
}

func TestStorageList(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	list, err := storage.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if list == nil || len(list) != 0 {
		t.Fatal("无凭据时应返回非 nil 的空列表")
	}
	for _, name := range []string{"z-work", "a-personal"} {
		credential := model.Credential{Name: name, Platform: model.PlatformGitHub, Username: "alice", Token: "test-token"}
		if err := storage.Create(ctx, &credential); err != nil {
			t.Fatal(err)
		}
	}
	list, err = storage.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "a-personal" || list[1].Name != "z-work" {
		t.Fatal("列表应包含所有凭据，并按名称排序")
	}
	for _, credential := range list {
		if credential.Token != "" {
			t.Fatal("列表查询不应读取 Token")
		}
		if credential.ID == 0 || credential.Platform != model.PlatformGitHub || credential.Username != "alice" ||
			credential.CreatedAt.IsZero() || credential.UpdatedAt.IsZero() {
			t.Fatal("列表应返回完整的非敏感字段")
		}
	}
}

func TestStorageUpdate(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	oldTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	original := model.Credential{
		Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "old-token",
		CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	other := model.Credential{Name: "other", Platform: model.PlatformGitHub, Token: "other-token"}
	for _, credential := range []*model.Credential{&original, &other} {
		if err := storage.Create(ctx, credential); err != nil {
			t.Fatal(err)
		}
	}
	update := model.Credential{
		ID: original.ID + 100, Name: original.Name, Platform: model.PlatformGitLab,
		Username: "", Token: "new-token", CreatedAt: time.Now(), UpdatedAt: oldTime,
	}
	if err := storage.Update(ctx, &update); err != nil {
		t.Fatal(err)
	}
	saved, err := storage.GetByName(ctx, original.Name)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Platform != update.Platform || saved.Username != "" || saved.Token != update.Token {
		t.Fatal("更新应写入平台、账号和 Token，包含账号的零值")
	}
	if saved.ID != original.ID || saved.Name != original.Name || !saved.CreatedAt.Equal(original.CreatedAt) {
		t.Fatal("更新不应改变 ID、名称或创建时间")
	}
	if !saved.UpdatedAt.After(original.UpdatedAt) {
		t.Fatal("更新应自动维护更新时间")
	}
	update.Token = ""
	if err := storage.Update(ctx, &update); err == nil {
		t.Fatal("空 Token 应被数据库约束拒绝")
	}
	afterFailure, err := storage.GetByName(ctx, original.Name)
	if err != nil {
		t.Fatal(err)
	}
	if afterFailure.Token != saved.Token || !afterFailure.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatal("更新失败不应改变原有凭据")
	}
	unchanged, err := storage.GetByName(ctx, other.Name)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Token != other.Token || unchanged.Platform != other.Platform {
		t.Fatal("更新不应影响其他凭据")
	}
}

func TestStorageDelete(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	for _, name := range []string{"work", "other"} {
		credential := model.Credential{Name: name, Platform: model.PlatformGitHub, Token: "test-token"}
		if err := storage.Create(ctx, &credential); err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.Delete(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.GetByName(ctx, "work"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("删除后不应再找到凭据，实际错误为 %v", err)
	}
	if _, err := storage.GetByName(ctx, "other"); err != nil {
		t.Fatalf("删除不应影响其他凭据: %v", err)
	}
	if err := storage.Delete(ctx, "work"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("重复删除应返回未找到错误，实际为 %v", err)
	}
}

func TestStorageUpdateMissing(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	credential := model.Credential{Name: "missing", Platform: model.PlatformGitHub, Token: "test-token"}
	if err := storage.Update(ctx, &credential); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("更新不存在的凭据应返回未找到错误，实际为 %v", err)
	}
	list, err := storage.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatal("更新不存在的凭据不应新增记录")
	}
	if err := storage.Update(ctx, nil); !errors.Is(err, gorm.ErrInvalidData) {
		t.Fatalf("空凭据应返回无效数据错误，实际为 %v", err)
	}
}
