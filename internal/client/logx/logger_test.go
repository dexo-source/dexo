package logx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOpen(t *testing.T) {
	for _, debug := range []bool{false, true} {
		name := "Info"
		if debug {
			name = "Debug"
		}
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "logs")
			now := func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }
			var console bytes.Buffer
			logger, closer, err := open(dir, Options{Debug: debug}, &console, now)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closer.Close() })
			logger.Debug("debug-entry")
			logger.Info("first-entry", "operation", "test")
			if err := closer.Close(); err != nil {
				t.Fatal(err)
			}
			logger, reopened, err := open(dir, Options{Debug: debug}, &console, now)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reopened.Close() })
			logger.Warn("second-entry")
			if err := reopened.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "2026-01-01.txt")
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var records []map[string]any
			for _, line := range bytes.Split(bytes.TrimSpace(content), []byte("\n")) {
				var record map[string]any
				if err := json.Unmarshal(line, &record); err != nil {
					t.Fatalf("每行文件日志都应为 JSON: %v", err)
				}
				records = append(records, record)
			}
			if debug {
				if len(records) != 3 || records[0]["level"] != "DEBUG" || !strings.Contains(console.String(), "[DEBUG] debug-entry") {
					t.Fatal("Debug 模式应向两处输出 Debug 日志")
				}
				records = records[1:]
			} else if len(records) != 2 || strings.Contains(console.String(), "debug-entry") {
				t.Fatal("默认模式应在两处过滤 Debug 日志")
			}
			if len(records) != 2 || records[0]["msg"] != "first-entry" || records[0]["operation"] != "test" || records[1]["level"] != "WARN" {
				t.Fatal("重复打开应追加日志并保留结构化字段")
			}
			if strings.Contains(console.String(), "[INFO] first-entry operation=test") != debug || !strings.Contains(console.String(), "[WARN] second-entry") {
				t.Fatal("默认控制台只显示 Warn 及以上，Debug 模式显示详细日志")
			}
			if !debug && strings.TrimSpace(console.String()) != "[WARN] second-entry" {
				t.Fatalf("默认警告应只带等级前缀: %q", console.String())
			}
			if strings.Contains(console.String(), "\x1b[") || bytes.Contains(content, []byte(`\u001b`)) {
				t.Fatal("重定向输出和 JSON 文件不应包含控制台颜色码")
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0600 {
					t.Fatalf("文件权限应为 0600，实际为 %o", info.Mode().Perm())
				}
			}
		})
	}
}

func TestDailyRotation(t *testing.T) {
	dir := t.TempDir()
	current := time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC)
	oldest := filepath.Join(dir, current.AddDate(0, 0, -29).Format(dailyFilename))
	if err := os.WriteFile(oldest, []byte("old record"), 0600); err != nil {
		t.Fatal(err)
	}
	logger, closer, err := open(dir, Options{}, io.Discard, func() time.Time { return current })
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	if _, err := os.Stat(oldest); err != nil {
		t.Fatal("第 30 天的日志应保留", err)
	}
	logger.Info("first-day")
	current = current.Add(2 * time.Minute)
	logger.Info("second-day")
	for _, day := range []struct{ date, message string }{
		{"2026-01-01", "first-day"},
		{"2026-01-02", "second-day"},
	} {
		content, err := os.ReadFile(filepath.Join(dir, day.date+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(content, &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != day.message {
			t.Fatal("跨天后日志应写入对应日期文件")
		}
	}
	if _, err := os.Stat(oldest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("跨天后应清理刚过期的日志，实际为 %v", err)
	}
}

func TestRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.FixedZone("local", 8*60*60))
	expired := now.AddDate(0, 0, -30).Format(dailyFilename)
	oldest := now.AddDate(0, 0, -29).Format(dailyFilename)
	future := now.AddDate(0, 0, 1).Format(dailyFilename)
	for _, name := range []string{expired, oldest, future, "notes.txt", "dexo.log", "2026-02-30.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	oldDirectory := "2020-01-01.txt"
	if err := os.Mkdir(filepath.Join(dir, oldDirectory), 0700); err != nil {
		t.Fatal(err)
	}
	_, closer, err := open(dir, Options{}, io.Discard, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	if _, err := os.Stat(filepath.Join(dir, expired)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("应清理 30 天之前的日志，实际为 %v", err)
	}
	for _, name := range []string{oldest, future, "notes.txt", "dexo.log", "2026-02-30.txt", oldDirectory} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("不应删除 %s: %v", name, err)
		}
	}
}
