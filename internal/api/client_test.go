package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchLegacyDaemon(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "q.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		var req Request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			serverDone <- err
			return
		}
		if req.Op != "watch" || !req.IncludeStats {
			serverDone <- errors.New("watch request must include queue stats")
			return
		}
		serverDone <- json.NewEncoder(conn).Encode(Response{Error: "unknown operation"})
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := Watch(ctx, socket, func(*Queue) { t.Error("unexpected queue") }); !errors.Is(err, ErrWatchUnsupported) {
		t.Errorf("Watch error = %v, want ErrWatchUnsupported", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}
