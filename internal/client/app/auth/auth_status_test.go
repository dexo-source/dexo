package auth

import (
	"context"
	"errors"
	"testing"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"

	"gorm.io/gorm"
)

func TestManagerStatus(t *testing.T) {
	for _, kind := range []model.Platform{model.PlatformGitHub, model.PlatformGitLab} {
		t.Run(string(kind), func(t *testing.T) {
			storage := newTestStorage(t)
			ctx := context.Background()
			original := model.Credential{Name: "work", Platform: kind, Username: "alice", Token: "stored-token"}
			if err := storage.Create(ctx, &original); err != nil {
				t.Fatal(err)
			}
			manager := NewManager(storage, newTestLogger())
			calls := 0
			manager.platforms = map[model.Platform]platform.Platform{
				kind: verifierFunc(func(ctx context.Context, token string) (string, error) {
					calls++
					if token != original.Token {
						t.Fatal("状态验证应使用本地保存的 Token")
					}
					return "renamed-account", nil
				}),
			}
			username, err := manager.Status(ctx, " work ")
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || username != "renamed-account" {
				t.Fatal("应返回平台当前账号名，而非本地缓存的账号名")
			}
			saved, err := storage.GetByName(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			if saved.Token != original.Token || saved.Username != original.Username ||
				!saved.UpdatedAt.Equal(original.UpdatedAt) {
				t.Fatal("状态验证不应修改本地凭据")
			}
		})
	}
}

func TestManagerStatusVerificationFailure(t *testing.T) {
	for _, verificationErr := range []error{platform.ErrInvalidToken, platform.ErrRateLimited, context.DeadlineExceeded} {
		t.Run(verificationErr.Error(), func(t *testing.T) {
			storage := newTestStorage(t)
			ctx := context.Background()
			original := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "stored-token"}
			if err := storage.Create(ctx, &original); err != nil {
				t.Fatal(err)
			}
			manager := NewManager(storage, newTestLogger())
			manager.platforms = map[model.Platform]platform.Platform{
				model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
					return "", verificationErr
				}),
			}
			username, err := manager.Status(ctx, "work")
			if username != "" || !errors.Is(err, verificationErr) {
				t.Fatalf("验证失败应返回空账号名并保留错误类型，实际为 %v", err)
			}
			saved, err := storage.GetByName(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			if saved.Token != original.Token || saved.Username != original.Username ||
				!saved.UpdatedAt.Equal(original.UpdatedAt) {
				t.Fatal("验证失败不应删除或修改原凭据")
			}
		})
	}
}

func TestManagerStatusRejectsInvalidInputAndMissingCredential(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			t.Fatal("无效输入或记录不存在时不应请求平台")
			return "", nil
		}),
	}
	for _, name := range []string{" ", "work\nother"} {
		if username, err := manager.Status(context.Background(), name); err == nil || username != "" {
			t.Fatal("无效名称应返回错误")
		}
	}
	if username, err := manager.Status(context.Background(), "missing"); username != "" || !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("记录不存在时应返回未找到错误，实际为 %v", err)
	}
}
