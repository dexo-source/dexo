package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"
)

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type verifierFunc func(context.Context, string) (string, error)

func (f verifierFunc) VerifyToken(ctx context.Context, token string) (string, error) {
	return f(ctx, token)
}

func (f verifierFunc) GetRepository(context.Context, string, platform.GetRepositoryInput) (*platform.Repository, error) {
	return nil, platform.ErrUnsupportedOperation
}

func (f verifierFunc) ListRepositories(context.Context, string, platform.ListRepositoriesInput) (*platform.ListRepositoriesResult, error) {
	return nil, platform.ErrUnsupportedOperation
}

func (f verifierFunc) CreateRepository(context.Context, string, platform.CreateRepositoryInput) (*platform.Repository, error) {
	return nil, platform.ErrUnsupportedOperation
}

func (f verifierFunc) ListOrganizations(context.Context, string, platform.ListOrganizationsInput) (*platform.ListOrganizationsResult, error) {
	return nil, platform.ErrUnsupportedOperation
}

func TestManagerRegister(t *testing.T) {
	for _, kind := range []model.Platform{model.PlatformGitHub, model.PlatformGitLab} {
		t.Run(string(kind), func(t *testing.T) {
			storage := newTestStorage(t)
			manager := NewManager(storage, newTestLogger())
			calls := 0
			manager.platforms = map[model.Platform]platform.Platform{
				kind: verifierFunc(func(ctx context.Context, token string) (string, error) {
					calls++
					if token != "test-token" {
						t.Fatal("应验证清理前后空白后的 Token")
					}
					return "alice", nil
				}),
			}
			credential, err := manager.Register(context.Background(), RegisterDTO{Name: " work ", Platform: kind, Token: " test-token "})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || credential.ID == 0 || credential.CreatedAt.IsZero() {
				t.Fatal("应验证一次并保存凭据")
			}
			saved, err := storage.GetByName(context.Background(), "work")
			if err != nil {
				t.Fatal(err)
			}
			if saved.ID != credential.ID || saved.Platform != kind || saved.Username != "alice" || saved.Token != "test-token" {
				t.Fatal("应保存所选平台、验证返回的账号名和对应 Token")
			}
			if _, err := manager.Register(context.Background(), RegisterDTO{Name: "work", Platform: kind, Token: "another-token"}); !errors.Is(err, ErrCredentialExists) {
				t.Fatalf("同名注册应返回名称已存在错误，实际为 %v", err)
			}
			if calls != 1 {
				t.Fatal("同名注册不应再次请求平台")
			}
			saved, err = storage.GetByName(context.Background(), "work")
			if err != nil {
				t.Fatal(err)
			}
			if saved.Token != "test-token" {
				t.Fatal("同名注册不应覆盖已有 Token")
			}
		})
	}
}

func TestManagerRegisterRejectsInvalidInput(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			t.Fatal("无效输入不应请求平台")
			return "", nil
		}),
	}
	for _, tc := range []struct {
		name  string
		kind  model.Platform
		token string
	}{
		{" ", model.PlatformGitHub, "test-token"},
		{"work\nother", model.PlatformGitHub, "test-token"},
		{"work", "unknown", "test-token"},
	} {
		if credential, err := manager.Register(context.Background(), RegisterDTO{Name: tc.name, Platform: tc.kind, Token: tc.token}); err == nil || credential != nil {
			t.Fatal("无效输入应返回错误且不返回凭据")
		}
	}
	list, err := storage.List(context.Background())
	if err != nil || len(list) != 0 {
		t.Fatal("无效输入不应写入数据库")
	}
}

func TestManagerRegisterVerificationFailure(t *testing.T) {
	for _, verificationErr := range []error{platform.ErrInvalidToken, platform.ErrRateLimited, context.DeadlineExceeded} {
		t.Run(verificationErr.Error(), func(t *testing.T) {
			storage := newTestStorage(t)
			manager := NewManager(storage, newTestLogger())
			manager.platforms = map[model.Platform]platform.Platform{
				model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
					return "", verificationErr
				}),
			}
			credential, err := manager.Register(context.Background(), RegisterDTO{Name: "work", Platform: model.PlatformGitHub, Token: "test-token"})
			if credential != nil || !errors.Is(err, verificationErr) {
				t.Fatalf("应保留平台错误类型，实际为 %v", err)
			}
			list, err := storage.List(context.Background())
			if err != nil || len(list) != 0 {
				t.Fatal("验证失败不应写入数据库")
			}
		})
	}
}

func TestManagerRegisterDatabaseFailure(t *testing.T) {
	storage := newTestStorage(t)
	manager := NewManager(storage, newTestLogger())
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			t.Fatal("数据库不可用时不应请求平台")
			return "", nil
		}),
	}
	sqlDB, err := storage.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	credential, err := manager.Register(context.Background(), RegisterDTO{Name: "work", Platform: model.PlatformGitHub, Token: "test-token"})
	if err == nil || credential != nil || errors.Is(err, ErrCredentialExists) {
		t.Fatal("数据库错误不应被当作记录不存在或注册成功")
	}
}
