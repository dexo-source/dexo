package cli

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// withProgress 在终端显示动效；调试模式和重定向输出使用普通文本。
// action 在当前 goroutine 执行，返回前停止动效，避免与后续输出交错。
func withProgress[T any](cmd *cobra.Command, title string, action func() (T, error)) (T, error) {
	var zero T
	if err := cmd.Context().Err(); err != nil {
		return zero, err
	}
	output := cmd.ErrOrStderr()
	debug, _ := cmd.Root().PersistentFlags().GetBool("debug")
	file, terminal := output.(*os.File)
	terminal = terminal && isatty.IsTerminal(file.Fd()) && os.Getenv("TERM") != "dumb" && !debug
	if !terminal {
		if _, err := fmt.Fprintln(output, title); err != nil {
			return zero, err
		}
		return action()
	}
	if _, err := fmt.Fprintf(output, "⠋ %s", title); err != nil {
		return zero, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		animateProgress(output, title, stop, cmd.Context().Done())
	}()
	defer func() {
		close(stop)
		<-done
	}()
	return action()
}

func animateProgress(output io.Writer, title string, stop, canceled <-chan struct{}) {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	defer fmt.Fprint(output, "\r\x1b[2K")
	for i := 1; ; i++ {
		select {
		case <-stop:
			return
		case <-canceled:
			return
		case <-ticker.C:
			if _, err := fmt.Fprintf(output, "\r\x1b[2K%c %s", frames[i%len(frames)], title); err != nil {
				return
			}
		}
	}
}
