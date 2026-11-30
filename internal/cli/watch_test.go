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
	m := sizedDashboard(80, 24)
	q := &api.Queue{
		Cards: []api.Card{{ID: 3, State: "reserved", Health: "OK", JobID: 21}},
		Stats: &api.QueueStats{Succeeded: 3, Failed: 2, Cancelled: 1, TimedOut: 1, Started: 7, MeanWait: 23 * time.Second},
		Jobs:  []api.Job{{ID: 22, Owner: "fixture", State: api.Queued, SubmittedAt: time.Now().Add(-10 * time.Second), Requested: []int{3, 6}, WaitReason: "waiting for the requested devices"}},
	}
	model, _ := m.Update(pollResult{queue: q, at: time.Now()})
	m = model.(dashboard)
	for _, part := range []string{"every 2s", "reserved", "#21", "fixture", "3,6", "waiting for the requested devices", "3 OK", "2 failed", "avg wait 23s", "oldest 10s"} {
		if !strings.Contains(ansi.Strip(m.View().Content), part) {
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

func sizedDashboard(width, height int) dashboard {
	m := newDashboard("", 2*time.Second)
	model, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return model.(dashboard)
}

func TestDashboardFitsAndSelects(t *testing.T) {
	m := sizedDashboard(49, 14)
	q := &api.Queue{
		Cards: []api.Card{{ID: 3, State: "free"}},
		Jobs:  []api.Job{{ID: 1, Owner: "fixture"}, {ID: 42, Owner: "bad\x1b[2J\nextra", State: api.Running}},
	}
	model, _ := m.Update(pollResult{queue: q, at: time.Now()})
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	content := ansi.Strip(model.View().Content)
	if !strings.Contains(content, "Job #42") || strings.Contains(content, "\nextra") {
		t.Fatalf("unexpected view after selection:\n%s", content)
	}
	lines := strings.Split(content, "\n")
	if len(lines) > 14 {
		t.Fatalf("too many lines: %d", len(lines))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 49 {
			t.Fatalf("wide line: %q", line)
		}
	}
	model, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if content := ansi.Strip(model.View().Content); !strings.Contains(content, "Device 3 · free") || strings.Contains(content, "Job #42") {
		t.Fatalf("unexpected device pane:\n%s", content)
	}
	model, _ = model.Update(tea.WindowSizeMsg{Width: 20, Height: 8})
	if content := ansi.Strip(model.View().Content); !strings.Contains(content, "Enlarge terminal") {
		t.Fatalf("unexpected small view:\n%s", content)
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
