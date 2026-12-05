package auth

import (
	"context"
	"errors"
	"testing"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"

	"gorm.io/gorm"
)

func TestManagerListAndDelete(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	for _, kind := range []model.Platform{model.PlatformGitHub, model.PlatformGitLab} {
		credential := model.Credential{Name: string(kind), Platform: kind, Username: "alice", Token: "test-token"}
		if err := storage.Create(ctx, &credential); err != nil {
			t.Fatal(err)
		}
	}
	manager := NewManager(storage, newTestLogger())
	noRequest := verifierFunc(func(context.Context, string) (string, error) {
		t.Fatal("列表和删除不应请求平台")
		return "", nil
	})
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: noRequest,
		model.PlatformGitLab: noRequest,
	}
	list, err := manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Token != "" || list[1].Token != "" {
		t.Fatal("业务层列表应包含本地凭据且不读取 Token")
	}
	for _, name := range []string{" ", "github\ngitlab"} {
		if err := manager.Delete(ctx, name); err == nil {
			t.Fatal("无效名称应被拒绝")
		}
	}
	if err := manager.Delete(ctx, " github "); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(ctx, "github"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("重复删除应保留未找到错误类型，实际为 %v", err)
	}
	list, err = manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "gitlab" {
		t.Fatal("应仅删除指定名称的本地凭据")
	}
}
