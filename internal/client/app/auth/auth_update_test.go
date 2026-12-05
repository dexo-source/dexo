package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"

	"gorm.io/gorm"
)

func TestManagerUpdate(t *testing.T) {
	for _, kind := range []model.Platform{model.PlatformGitHub, model.PlatformGitLab} {
		t.Run(string(kind), func(t *testing.T) {
			storage := newTestStorage(t)
			ctx := context.Background()
			oldTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			original := model.Credential{
				Name: "work", Platform: kind, Username: "alice", Token: "old-token",
				CreatedAt: oldTime, UpdatedAt: oldTime,
			}
			if err := storage.Create(ctx, &original); err != nil {
				t.Fatal(err)
			}
			manager := NewManager(storage, newTestLogger())
			calls := 0
			manager.platforms = map[model.Platform]platform.Platform{
				kind: verifierFunc(func(ctx context.Context, token string) (string, error) {
					calls++
					if token != "new-token" {
						t.Fatal("应验证清理前后空白后的新 Token")
					}
					saved, err := storage.GetByName(ctx, "work")
					if err != nil {
						t.Fatal(err)
					}
					if saved.Token != original.Token || saved.Username != original.Username {
						t.Fatal("验证完成前不应修改原凭据")
					}
					return "bob", nil
				}),
			}
			if err := manager.Update(ctx, " work ", " new-token "); err != nil {
				t.Fatal(err)
			}
			saved, err := storage.GetByName(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || saved.Token != "new-token" || saved.Username != "bob" {
				t.Fatal("应验证一次，并保存新 Token 及其所属账号名")
			}
			if saved.ID != original.ID || saved.Name != original.Name || saved.Platform != kind ||
				!saved.CreatedAt.Equal(original.CreatedAt) || !saved.UpdatedAt.After(original.UpdatedAt) {
				t.Fatal("应保留原 ID、名称、平台和创建时间，并自动更新时间")
			}
		})
	}
}

func TestManagerUpdateVerificationFailure(t *testing.T) {
	for _, verificationErr := range []error{platform.ErrInvalidToken, platform.ErrRateLimited, context.DeadlineExceeded} {
		t.Run(verificationErr.Error(), func(t *testing.T) {
			storage := newTestStorage(t)
			ctx := context.Background()
			original := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "old-token"}
			if err := storage.Create(ctx, &original); err != nil {
				t.Fatal(err)
			}
			manager := NewManager(storage, newTestLogger())
			manager.platforms = map[model.Platform]platform.Platform{
				model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
					return "", verificationErr
				}),
			}
			if err := manager.Update(ctx, "work", "new-token"); !errors.Is(err, verificationErr) {
				t.Fatalf("应返回验证错误并保留错误类型，实际为 %v", err)
			}
			saved, err := storage.GetByName(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			if saved.Token != original.Token || saved.Username != original.Username ||
				!saved.UpdatedAt.Equal(original.UpdatedAt) {
				t.Fatal("验证失败后原凭据和更新时间应保持不变")
			}
		})
	}
}

func TestManagerUpdateRejectsInvalidInputAndMissingCredential(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			t.Fatal("无效输入或记录不存在时不应请求平台")
			return "", nil
		}),
	}
	for _, input := range [][2]string{{" ", "new-token"}, {"work\nother", "new-token"}, {"work", " "}, {"work", "new\ntoken"}} {
		if err := manager.Update(context.Background(), input[0], input[1]); err == nil {
			t.Fatal("无效输入应返回错误")
		}
	}
	if err := manager.Update(context.Background(), "missing", "new-token"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("记录不存在时应返回未找到错误，实际为 %v", err)
	}
	list, err := storage.List(context.Background())
	if err != nil || len(list) != 0 {
		t.Fatal("更新失败不应新增记录")
	}
}

func TestManagerUpdatePreservesCredentialOnWriteFailure(t *testing.T) {
	storage := newTestStorage(t)
	ctx := context.Background()
	original := model.Credential{Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "old-token"}
	if err := storage.Create(ctx, &original); err != nil {
		t.Fatal(err)
	}
	if err := storage.db.Exec(`CREATE TRIGGER reject_update BEFORE UPDATE ON credentials
		BEGIN SELECT RAISE(ABORT, 'test write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	manager := NewManager(storage, newTestLogger())
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) { return "bob", nil }),
	}
	if err := manager.Update(ctx, "work", "new-token"); err == nil {
		t.Fatal("数据库写入失败应返回错误")
	}
	saved, err := storage.GetByName(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Token != original.Token || saved.Username != original.Username || !saved.UpdatedAt.Equal(original.UpdatedAt) {
		t.Fatal("写入失败应保留原凭据")
	}
}
