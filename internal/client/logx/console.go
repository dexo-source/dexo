package logx

import (
	"io"
	"log/slog"

	"github.com/lmittmann/tint"
)

func newConsoleHandler(output io.Writer, level slog.Level, color bool) slog.Handler {
	return tint.NewTextHandler(output, &tint.Options{
		Level:      level,
		TimeFormat: "15:04:05.000",
		NoColor:    !color,
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			if len(groups) == 0 && attr.Key == slog.TimeKey && level > slog.LevelDebug {
				return slog.Attr{}
			}
			if len(groups) != 0 || attr.Key != slog.LevelKey {
				return attr
			}
			level := attr.Value.Any().(slog.Level)
			var color uint8
			switch {
			case level >= slog.LevelError:
				color = 9 // 红色
			case level >= slog.LevelWarn:
				color = 11 // 黄色
			case level >= slog.LevelInfo:
				color = 10 // 绿色
			default:
				color = 12 // 蓝色
			}
			return tint.Attr(color, slog.String(slog.LevelKey, "["+level.String()+"]"))
		},
	})
}
