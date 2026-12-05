package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestProgressPlainOutput(t *testing.T) {
	var output bytes.Buffer
	cmd := NewRootCommand()
	cmd.SetContext(context.Background())
	cmd.SetErr(&output)
	wantErr := errors.New("operation failed")
	result, err := withProgress(cmd, "正在克隆…", func() (int, error) {
		return 42, wantErr
	})
	if result != 42 || !errors.Is(err, wantErr) || output.String() != "正在克隆…\n" {
		t.Fatalf("重定向时应使用普通文本并保留操作结果: %d / %v / %q", result, err, output.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd.SetContext(ctx)
	output.Reset()
	_, err = withProgress(cmd, "正在克隆…", func() (int, error) {
		t.Fatal("取消后不应执行操作")
		return 0, nil
	})
	if !errors.Is(err, context.Canceled) || output.Len() != 0 {
		t.Fatal("取消后应直接返回且不输出进度")
	}
}

func TestProgressAnimationStops(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed", true: "canceled"}[canceled], func(t *testing.T) {
			output := &progressTestWriter{frame: make(chan struct{}, 1)}
			stop, done := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				animateProgress(output, "正在克隆…", stop, ctx.Done())
				close(done)
			}()
			select {
			case <-output.frame:
			case <-time.After(2 * time.Second):
				t.Fatal("耗时操作应持续刷新动效")
			}
			if canceled {
				cancel()
			} else {
				close(stop)
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("动效未停止")
			}
			if !strings.Contains(output.String(), "正在克隆…") || !strings.HasSuffix(output.String(), "\r\x1b[2K") {
				t.Fatalf("结束时应清除动效: %q", output.String())
			}
		})
	}
}

type progressTestWriter struct {
	bytes.Buffer
	frame chan struct{}
}

func (w *progressTestWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	select {
	case w.frame <- struct{}{}:
	default:
	}
	return n, err
}
