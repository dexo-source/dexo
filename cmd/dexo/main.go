package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"dexo/internal/client/cli"

	"charm.land/huh/v2"
)

func main() {
	if err := run(); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, huh.ErrUserAborted) {
			fmt.Fprintln(os.Stderr, "操作终止")
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "[ERROR]", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := cli.Execute(ctx, os.Args[1:])
	if ctx.Err() != nil {
		// 表单库可能将上下文取消转换成超时错误，保留中断的真实原因。
		return errors.Join(ctx.Err(), err)
	}
	return err
}
