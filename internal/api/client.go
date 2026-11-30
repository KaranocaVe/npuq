package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const maxResponseBytes = 64 << 20

// ErrWatchUnsupported indicates that the connected daemon predates queue streaming.
var ErrWatchUnsupported = errors.New("npuq daemon does not support queue watching")

func Call(ctx context.Context, socket string, req Request) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return Response{}, fmt.Errorf("connect to npuq at %s: %w", socket, err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var result Response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponseBytes)).Decode(&result); err != nil {
		return Response{}, fmt.Errorf("read npuq response: %w", err)
	}
	if result.Error != "" {
		return Response{}, errors.New(result.Error)
	}
	return result, nil
}

// Watch receives queue snapshots until the context is cancelled or the stream fails.
// It calls onQueue synchronously for each snapshot, including heartbeats.
func Watch(ctx context.Context, socket string, onQueue func(*Queue)) error {
	var dialer net.Dialer
	dialer.Timeout = 15 * time.Second
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("connect to npuq at %s: %w", socket, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(conn).Encode(Request{Op: "watch", IncludeStats: true}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("send npuq watch request: %w", err)
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(nil, maxResponseBytes)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(3 * WatchHeartbeat))
		if !scanner.Scan() {
			break
		}
		var result Response
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			return fmt.Errorf("read npuq watch response: %w", err)
		}
		if result.Error == "unknown operation" {
			return ErrWatchUnsupported
		}
		if result.Error != "" {
			return errors.New(result.Error)
		}
		if result.Queue == nil {
			return errors.New("npuq watch response omitted the queue")
		}
		if ctx.Err() == nil {
			onQueue(result.Queue)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read npuq watch response: %w", err)
	}
	return io.EOF
}
