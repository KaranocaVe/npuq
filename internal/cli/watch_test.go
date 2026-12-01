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
	model, _ := m.Update(queueUpdate{queue: q, at: time.Now()})
	m = model.(dashboard)
	for _, part := range []string{"every 2s", "reserved", "#21", "fixture", "3,6", "waiting for the requested devices", "3 OK", "2 failed", "avg wait 23s", "oldest 10s"} {
		if !strings.Contains(ansi.Strip(m.View().Content), part) {
			t.Fatalf("missing %q in view:\n%s", part, m.View().Content)
		}
	}
	model, _ = m.Update(queueUpdate{err: errors.New("offline")})
	m = model.(dashboard)
	if content := m.View().Content; !strings.Contains(content, "Disconnected") || !strings.Contains(content, "#21") {
		t.Fatalf("unexpected disconnected view:\n%s", content)
	}
	model, _ = m.Update(queueUpdate{queue: &api.Queue{}, at: time.Now()})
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
	model, _ := m.Update(queueUpdate{queue: q, at: time.Now()})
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

func TestDashboardMouseSelectLogsAndCancel(t *testing.T) {
	m := sizedDashboard(90, 14)
	m.uid = 1000
	q := &api.Queue{
		Cards: []api.Card{{ID: 3, State: "free"}, {ID: 6, State: "free"}},
		Jobs: []api.Job{{ID: 21, UID: 1001, Owner: "other", State: api.Queued},
			{ID: 22, UID: 1000, Owner: "self", State: api.Running}},
	}
	model, _ := m.Update(queueUpdate{queue: q, at: time.Now(), stream: true})
	if view := model.View(); !strings.Contains(ansi.Strip(view.Content), "Live stream") || view.MouseMode == tea.MouseModeNone {
		t.Fatalf("unexpected mouse view: %+v", view)
	}
	click := func(x, y int) tea.Cmd {
		t.Helper()
		var cmd tea.Cmd
		model, cmd = model.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		return cmd
	}
	click(m.live.devices.x+2, m.live.devices.tableRow()+1)
	if got := model.(dashboard); got.jobsFocused || got.devices.cursor != 1 {
		t.Fatal("mouse did not select device 6")
	}
	click(m.live.jobs.x+2, m.live.jobs.tableRow())
	if cmd := click(2, 13); cmd != nil {
		t.Fatal("mouse opened another user's logs")
	}
	click(m.live.jobs.x+2, m.live.jobs.tableRow()+1)
	if cmd := click(2, 13); cmd == nil || model.(dashboard).logJob != 22 {
		t.Fatal("mouse did not open selected job logs")
	}
	model, _ = model.Update(actionResult{op: "logs", id: 22, request: model.(dashboard).logRequest, res: api.Response{Log: "line from job\n"}})
	if !strings.Contains(ansi.Strip(model.View().Content), "line from job") {
		t.Fatal("job output missing from viewport")
	}
	click(2, toolbarRow)
	click(9, 13)
	if got := model.(dashboard).confirm; got != 22 {
		t.Fatalf("confirmation targets %d", got)
	}
	click(2, toolbarRow)
	if model.(dashboard).confirm != 0 {
		t.Fatal("keep job did not close confirmation")
	}
	click(9, 13)
	if cmd := click(13, toolbarRow); cmd == nil || !model.(dashboard).actionPending {
		t.Fatal("confirmation did not request cancellation")
	}
}

func TestDashboardWheelAndMouseAfterScroll(t *testing.T) {
	m := sizedDashboard(55, 15)
	q := &api.Queue{}
	for i := int64(1); i <= 8; i++ {
		q.Jobs = append(q.Jobs, api.Job{ID: i, State: api.Queued})
	}
	model, _ := m.Update(queueUpdate{queue: q, at: time.Now(), stream: true})
	model, _ = model.Update(tea.MouseWheelMsg{X: 10, Y: m.live.jobs.tableRow(), Button: tea.MouseWheelDown})
	model, _ = model.Update(tea.MouseWheelMsg{X: 10, Y: m.live.jobs.tableRow(), Button: tea.MouseWheelDown})
	if got := model.(dashboard).jobs.first; got == 0 {
		t.Fatal("wheel did not scroll")
	}
	first := model.(dashboard).jobs.first
	model, _ = model.Update(tea.MouseClickMsg{X: 10, Y: m.live.jobs.tableRow(), Button: tea.MouseLeft})
	if job, _ := model.(dashboard).selectedJob(); job.ID != q.Jobs[first].ID {
		t.Fatalf("click selected job %d, expected %d", job.ID, q.Jobs[first].ID)
	}
}

func TestDashboardHardwareInspectorAndHelp(t *testing.T) {
	m := sizedDashboard(120, 26)
	core, temp := 0, 34
	q := &api.Queue{
		Cards: []api.Card{
			{ID: 0, Health: "OK", State: "free", BackgroundProcesses: 1, Telemetry: &api.CardTelemetry{
				CorePercent: &core, Temperature: &temp, HBM: &api.HBMMemory{UsedMiB: 4096, TotalMiB: 65536},
			}},
			{ID: 7, Health: "OK", State: "reserved", JobID: 19},
		},
		Jobs: []api.Job{{ID: 19, State: api.Running}},
	}
	now := time.Now()
	model, _ := m.Update(queueUpdate{queue: q, at: now, stream: true})
	model, _ = model.Update(clockTick(now.Add(time.Second)))
	model, _ = model.Update(tea.MouseClickMsg{X: 6, Y: m.live.devices.tableRow(), Button: tea.MouseLeft})
	got := model.(dashboard)
	if got.jobsFocused || got.devices.cursor != 0 || len(got.activity) != 1 || got.activity[0].reserved != 1 {
		t.Fatal("device table or live activity did not use the current queue")
	}
	content := ansi.Strip(model.View().Content)
	for _, part := range []string{"NPU 0", "Allowed processes  1", "AI Core    0%", "4.0 / 64.0 GiB", "34°C", "Last 60s"} {
		if !strings.Contains(content, part) {
			t.Fatalf("missing %q in %s", part, content)
		}
	}
	model, _ = model.Update(tea.MouseClickMsg{X: 118, Y: 25, Button: tea.MouseLeft})
	if !strings.Contains(ansi.Strip(model.View().Content), "Keyboard shortcuts") {
		t.Fatal("mouse did not open help")
	}
	model, _ = model.Update(dashboardKey("esc"))
	if got := model.(dashboard); got.helpOpen || got.jobsFocused || got.devices.cursor != 0 {
		t.Fatal("closing help discarded the active selection")
	}
}
