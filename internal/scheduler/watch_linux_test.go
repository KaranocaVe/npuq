//go:build linux

package scheduler

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func TestQueueWatch(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "run", "q.sock")
	tool := filepath.Join(dir, "npu-smi")
	const fakeSMI = `#!/bin/sh
if [ "$2" = -m ]; then
  printf '0 0 3 Ascend 910B3\n'
  exit
fi
fixture=${0%/*}
if [ -e "$fixture/probed" ]; then
  while [ ! -e "$fixture/resume-probes" ]; do sleep 0.05; done
fi
touch "$fixture/probed"
printf '| 0 910B3 | OK |\n'
printf '| NPU     Chip | Process id | Process name | Process memory(MB) |\n'
if [ -e "$fixture/busy" ]; then
  printf '| 0 0 | 123 | external | 1 |\n'
else
  printf '| No running processes found in NPU 0 |\n'
fi
`
	if err := os.WriteFile(tool, []byte(fakeSMI), 0700); err != nil {
		t.Fatal(err)
	}
	busy := filepath.Join(dir, "busy")
	if err := os.WriteFile(busy, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	daemonDone := make(chan struct{})
	var serveErr error
	go func() {
		defer close(daemonDone)
		serveErr = Serve(ctx, Options{
			Socket: socket, StateDir: filepath.Join(dir, "state"),
			NPUSMI: tool, PollInterval: 100 * time.Millisecond,
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-daemonDone:
			if serveErr != nil {
				t.Error(serveErr)
			}
		case <-time.After(3 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	clientCtx, cancelClient := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancelClient()
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		select {
		case <-daemonDone:
			t.Fatalf("daemon stopped before listening: %v", serveErr)
		case <-clientCtx.Done():
			t.Fatal("daemon did not start listening")
		case <-time.After(10 * time.Millisecond):
		}
	}

	updates := make(chan *api.Queue, 8)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- api.Watch(clientCtx, socket, func(q *api.Queue) {
			select {
			case updates <- q:
			case <-clientCtx.Done():
			}
		})
	}()
	next := func() *api.Queue {
		t.Helper()
		select {
		case q := <-updates:
			return q
		case err := <-watchDone:
			t.Fatalf("watch stopped before the next snapshot: %v", err)
		case <-time.After(2 * time.Second):
			t.Fatal("watch did not send the next snapshot")
		}
		return nil
	}

	q := next()
	if q.Stats == nil || len(q.Jobs) != 0 || len(q.Cards) != 1 || q.Cards[0].ID != 3 {
		t.Fatalf("unexpected initial queue: %+v", q)
	}
	if q.Cards[0].State == "unknown" {
		q = next()
	}
	if q.Cards[0].State != "external" {
		t.Fatalf("device state = %q, want external", q.Cards[0].State)
	}

	reply, err := api.Call(clientCtx, socket, api.Request{Op: "submit", Submit: &api.Submit{
		Cards: 1, TimeLimit: time.Second, NoEnv: true, Dir: dir, Argv: []string{"/bin/true"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	q = next()
	if len(q.Jobs) != 1 || q.Jobs[0].ID != reply.Job.ID || q.Jobs[0].State != api.Queued ||
		q.Jobs[0].Spec != nil || q.Jobs[0].Message != "" {
		t.Fatalf("unexpected queue after submission: %+v", q)
	}
	if _, err := api.Call(clientCtx, socket, api.Request{Op: "cancel", JobID: reply.Job.ID}); err != nil {
		t.Fatal(err)
	}
	q = next()
	if len(q.Jobs) != 0 || q.Stats == nil || q.Stats.Cancelled != 1 {
		t.Fatalf("unexpected queue after cancellation: %+v", q)
	}

	if err := os.Remove(busy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "resume-probes"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if q := next(); q.Cards[0].State != "free" {
		t.Fatalf("device state = %q, want free", q.Cards[0].State)
	}
	select {
	case q := <-updates:
		t.Fatalf("unchanged probes produced another snapshot: %+v", q)
	case err := <-watchDone:
		t.Fatalf("watch ended before shutdown: %v", err)
	case <-time.After(250 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-watchDone:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("watch error after daemon shutdown = %v, want EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("daemon shutdown did not close the watch")
	}
}
