//go:build linux

package scheduler

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func (d *daemon) serveWatch(ctx context.Context, conn *net.UnixConn, includeStats bool) {
	encoder := json.NewEncoder(conn)
	select {
	case d.watchSlots <- struct{}{}:
		defer d.endWatch()
	default:
		_ = encoder.Encode(api.Response{Error: "too many queue watchers"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	disconnected := make(chan struct{})
	go func() {
		defer close(disconnected)
		var input [1]byte
		_, _ = conn.Read(input[:])
		_ = conn.Close()
	}()
	defer func() {
		_ = conn.Close()
		<-disconnected
	}()

	d.mu.Lock()
	d.refreshQueue(false)
	response, updated := d.lastQueue, d.queueUpdated
	d.mu.Unlock()
	for ctx.Err() == nil {
		if !includeStats && response.Queue != nil {
			queue := *response.Queue
			queue.Stats = nil
			response.Queue = &queue
		}
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := encoder.Encode(response); err != nil || response.Error != "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-disconnected:
			return
		case <-updated:
		}
		d.mu.Lock()
		response, updated = d.lastQueue, d.queueUpdated
		d.mu.Unlock()
	}
}

func (d *daemon) endWatch() {
	d.mu.Lock()
	defer d.mu.Unlock()
	<-d.watchSlots
	if len(d.watchSlots) == 0 {
		d.lastQueue = api.Response{}
		d.queueUpdated = nil
	}
}

func (d *daemon) queueHeartbeat(ctx context.Context) {
	ticker := time.NewTicker(api.WatchHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.mu.Lock()
			d.refreshQueue(true)
			d.mu.Unlock()
		}
	}
}

// With the daemon mutex held, refreshQueue replaces the immutable snapshot
// shared by all watchers. Closing its channel wakes them without blocking.
func (d *daemon) refreshQueue(heartbeat bool) {
	if len(d.watchSlots) == 0 {
		return
	}
	queue, err := d.queue(true)
	response := api.Response{Queue: &queue}
	if err != nil {
		response = api.Response{Error: err.Error()}
	}
	if !heartbeat && reflect.DeepEqual(response, d.lastQueue) {
		return
	}
	if d.queueUpdated != nil {
		close(d.queueUpdated)
	}
	d.lastQueue = response
	d.queueUpdated = make(chan struct{})
}
