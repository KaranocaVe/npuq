package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/KaranocaVe/npuq/internal/cli"
)

var version = "dev"

func main() {
	if len(os.Args) == 3 && os.Args[1] == "__supervise" {
		if err := supervise(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := cli.New(version, serve, doctor).ExecuteContext(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "npuq:", err)
	}
	os.Exit(cli.ExitCode(err))
}
