package logx

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestConsoleLevelColors(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(newConsoleHandler(&output, slog.LevelDebug, true))
	for _, level := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
		logger.Log(context.Background(), level, "message")
	}
	for _, expected := range []string{
		"\x1b[94m[DEBUG]",
		"\x1b[92m[INFO]",
		"\x1b[93m[WARN]",
		"\x1b[91m[ERROR]",
	} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("控制台等级应有对应的颜色和标签，缺少 %q", expected)
		}
	}
}
