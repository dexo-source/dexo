package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"
)

func TestManagerOperationLogs(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	storage := newTestStorage(t)
	manager := NewManager(storage, logger)
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) { return "alice", nil }),
	}
	ctx := context.Background()
	if _, err := manager.Register(ctx, RegisterDTO{Name: "work", Platform: model.PlatformGitHub, Token: "secret-original-token"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Status(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Update(ctx, "work", "secret-replacement-token"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-original-token", "secret-replacement-token"} {
		if strings.Contains(output.String(), secret) {
			t.Fatal("操作日志不应包含 Token")
		}
	}
	results := make(map[string]string)
	for _, line := range bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if _, ok := record["project_dir"]; ok {
			t.Fatal("auth 是全局功能，日志不应包含项目目录")
		}
		if record["credential"] != "work" {
			continue
		}
		if record["module"] != "auth" {
			t.Fatal("操作日志应包含模块")
		}
		results[record["msg"].(string)] = record["level"].(string)
	}
	if len(results) != 4 || results["凭据注册成功"] != "INFO" || results["凭据更新成功"] != "INFO" ||
		results["凭据删除成功"] != "INFO" || results["凭据验证成功"] != "DEBUG" {
		t.Fatal("应按操作类型记录结果及对应等级")
	}
}

func TestManagerFailureLogDoesNotExposeErrorText(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	storage := newTestStorage(t)
	manager := NewManager(storage, logger)
	const secret = "secret-in-upstream-error"
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			return "", fmt.Errorf("upstream response contains %s: %w", secret, platform.ErrInvalidToken)
		}),
	}
	_, err := manager.Register(context.Background(), RegisterDTO{Name: "work", Platform: model.PlatformGitHub, Token: secret})
	if !errors.Is(err, platform.ErrInvalidToken) {
		t.Fatal("日志接入不应改变业务错误类型")
	}
	text := output.String()
	if strings.Contains(text, secret) || strings.Contains(text, "upstream response") {
		t.Fatal("失败日志不应包含 Token 或下游错误原文")
	}
	if !strings.Contains(text, `"level":"WARN"`) || !strings.Contains(text, `"msg":"平台身份验证失败"`) {
		t.Fatal("失败日志应记录明确的提示")
	}
}

func TestManagerCancellationDoesNotLogFailure(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	manager := NewManager(newTestStorage(t), logger)
	manager.platforms = map[model.Platform]platform.Platform{
		model.PlatformGitHub: verifierFunc(func(context.Context, string) (string, error) {
			return "", context.Canceled
		}),
	}
	_, err := manager.Register(context.Background(), RegisterDTO{
		Name: "work", Platform: model.PlatformGitHub, Token: "secret-token",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
	for _, forbidden := range []string{`"level":"WARN"`, `"level":"ERROR"`, "secret-token", "验证失败"} {
		if strings.Contains(output.String(), forbidden) {
			t.Fatal("用户取消不应记录为认证失败或泄露 Token")
		}
	}
}
