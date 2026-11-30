package main

import (
	"context"
	"io"

	"github.com/KaranocaVe/npuq/internal/cli"
	"github.com/KaranocaVe/npuq/internal/runner"
	"github.com/KaranocaVe/npuq/internal/scheduler"
)

func serve(ctx context.Context, opts cli.ServeOptions) error {
	return scheduler.Serve(ctx, scheduler.Options(opts))
}

func doctor(ctx context.Context, opts cli.DoctorOptions, out io.Writer) error {
	return scheduler.Doctor(ctx, opts.Socket, opts.NPUSMI, out)
}

func supervise(dir string) error { return runner.Supervise(dir) }
