package logx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const dailyFilename = "2006-01-02.txt"

// dailyWriter 在写入时检查日期，切换文件并清理过期日志。
type dailyWriter struct {
	mu     sync.Mutex
	dir    string
	date   string
	file   *os.File
	now    func() time.Time
	closed bool
}

func newDailyWriter(dir string, now func() time.Time) (*dailyWriter, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}
	w := &dailyWriter{dir: dir, now: now}
	if err := w.rotate(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *dailyWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if err := w.rotate(); err != nil {
		return 0, err
	}
	return w.file.Write(data)
}

func (w *dailyWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.file == nil {
		w.closed = true
		return nil
	}
	w.closed = true
	return w.file.Close()
}

// rotate 由构造函数或持锁的 Write 调用。
func (w *dailyWriter) rotate() error {
	now := w.now()
	date := now.Format(dailyFilename)
	if date == w.date {
		return nil
	}
	file, err := os.OpenFile(filepath.Join(w.dir, date), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("打开日志文件失败: %w", err)
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return fmt.Errorf("设置日志文件权限失败: %w", err)
	}
	if w.file != nil {
		err := w.file.Close()
		w.file, w.date = nil, ""
		if err != nil {
			file.Close()
			return fmt.Errorf("关闭前一日志文件失败: %w", err)
		}
	}
	if err := w.removeExpired(now); err != nil {
		file.Close()
		return err
	}
	w.file, w.date = file, date
	return nil
}

func (w *dailyWriter) removeExpired(now time.Time) error {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return fmt.Errorf("读取日志目录失败: %w", err)
	}
	// 保留今天及之前 29 个自然日，按日期判断，不依赖文件修改时间。
	cutoff := now.AddDate(0, 0, -29).Format(dailyFilename)
	for _, entry := range entries {
		name := entry.Name()
		day, err := time.Parse(dailyFilename, name)
		if !entry.Type().IsRegular() || err != nil || day.Format(dailyFilename) != name || name >= cutoff {
			continue
		}
		if err := os.Remove(filepath.Join(w.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("清理过期日志失败: %w", err)
		}
	}
	return nil
}
