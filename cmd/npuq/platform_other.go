//go:build !linux

package main

import (
	"context"
	"errors"
	"io"

	"github.com/KaranocaVe/npuq/internal/cli"
)

var errLinux = errors.New("the npuq scheduler and device diagnostics require Linux")

func serve(context.Context, cli.ServeOptions) error              { return errLinux }
func doctor(context.Context, cli.DoctorOptions, io.Writer) error { return errLinux }
func supervise(string) error                                     { return errLinux }
