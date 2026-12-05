// Package logx 负责客户端日志初始化。
package logx

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/mattn/go-isatty"
)

type Options struct {
	Debug bool // 开启控制台和文件的 Debug 日志。
}

// Open 创建控制台日志和按天保存的 JSON 日志。默认控制台 Warn，文件 Info。
// 文件位于用户配置目录下的 dexo/logs/YYYY-MM-DD.txt，只保留最近 30 天。
// 调用方负责关闭返回的 closer。
func Open(options Options) (*slog.Logger, io.Closer, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, nil, fmt.Errorf("获取用户配置目录失败: %w", err)
	}
	return open(filepath.Join(dir, "dexo", "logs"), options, os.Stderr, time.Now)
}

func open(dir string, options Options, stderr io.Writer, now func() time.Time) (*slog.Logger, io.Closer, error) {
	file, err := newDailyWriter(dir, now)
	if err != nil {
		return nil, nil, err
	}
	level := slog.LevelInfo
	consoleLevel := slog.LevelWarn
	if options.Debug {
		level = slog.LevelDebug
		consoleLevel = slog.LevelDebug
	}
	handlerOptions := &slog.HandlerOptions{Level: level}
	color := false
	if file, ok := stderr.(*os.File); ok && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
		color = isatty.IsTerminal(file.Fd())
	}
	handler := slog.NewMultiHandler(
		newConsoleHandler(stderr, consoleLevel, color),
		slog.NewJSONHandler(file, handlerOptions),
	)
	return slog.New(handler), file, nil
}
