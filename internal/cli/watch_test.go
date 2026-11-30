package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func TestDashboardRenderAndReconnect(t *testing.T) {
	m := dashboard{height: 24, width: 80, interval: 2 * time.Second}
	q := &api.Queue{
		Cards: []api.Card{{ID: 3, State: "reserved", Health: "OK", JobID: 21}},
		Jobs:  []api.Job{{ID: 22, Owner: "fixture", State: api.Queued, Requested: []int{3, 6}, WaitReason: "waiting for the requested devices"}},
	}
	model, _ := m.Update(pollResult{queue: q, at: time.Now()})
	m = model.(dashboard)
	for _, part := range []string{"Refresh 2s", "reserved", "#21", "fixture", "3,6", "waiting for the requested devices"} {
		if !strings.Contains(m.View().Content, part) {
			t.Fatalf("missing %q in view:\n%s", part, m.View().Content)
		}
	}
	model, _ = m.Update(pollResult{err: errors.New("offline")})
	m = model.(dashboard)
	if content := m.View().Content; !strings.Contains(content, "Disconnected") || !strings.Contains(content, "#21") {
		t.Fatalf("unexpected disconnected view:\n%s", content)
	}
	model, _ = m.Update(pollResult{queue: &api.Queue{}, at: time.Now()})
	if content := model.View().Content; strings.Contains(content, "Disconnected") || !strings.Contains(content, "No active jobs.") {
		t.Fatalf("unexpected recovered view:\n%s", content)
	}
}

func TestDashboardFitsAndScrolls(t *testing.T) {
	m := dashboard{height: 8, width: 25, queue: &api.Queue{
		Cards: []api.Card{{ID: 3, State: "free"}},
		Jobs:  []api.Job{{ID: 42, Owner: "操作员\x1b[2J\nextra", State: api.Running}},
	}}
	model, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	content := model.View().Content
	if strings.ContainsAny(content, "\x1b") || !strings.Contains(content, "42") {
		t.Fatalf("unexpected view after scrolling:\n%s", content)
	}
	lines := strings.Split(content, "\n")
	if len(lines) > 8 {
		t.Fatalf("too many lines: %d", len(lines))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 25 {
			t.Fatalf("wide line: %q", line)
		}
	}
}

func TestDashboardManualRefreshDoesNotOverlap(t *testing.T) {
	m := dashboard{fetching: true}
	key := tea.KeyPressMsg{Code: 'r', Text: "r"}
	model, cmd := m.Update(key)
	if cmd != nil {
		t.Fatal("started a new poll while busy")
	}
	model, _ = model.Update(pollResult{queue: &api.Queue{}, at: time.Now()})
	_, cmd = model.Update(key)
	if cmd == nil {
		t.Fatal("manual refresh did not poll")
	}
}
