package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func TestLiveDashboardDrilldowns(t *testing.T) {
	for _, size := range [][2]int{{126, 26}, {112, 21}, {80, 24}, {90, 14}, {48, 14}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := sizedDashboard(size[0], size[1])
			var model tea.Model = m
			step := func(msg tea.Msg) tea.Cmd {
				var cmd tea.Cmd
				model, cmd = model.Update(msg)
				m = model.(dashboard)
				return cmd
			}
			click := func(x, y int) tea.Cmd {
				return step(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			}
			queue := &api.Queue{Cards: []api.Card{{ID: 0}, {ID: 7}},
				Jobs: []api.Job{{ID: 32, State: api.Running}, {ID: 33, State: api.Queued}}}
			step(queueUpdate{queue: queue, at: time.Now(), stream: true})
			step(recentResult{jobs: []api.Job{{ID: 31, Owner: "bubu", State: api.Failed}}})
			lines := strings.Split(ansi.Strip(m.View().Content), "\n")
			if len(lines) != m.height || strings.Contains(strings.Join(lines, "\n"), "[Queue]") {
				t.Fatalf("wrong live layout:\n%s", strings.Join(lines, "\n"))
			}
			for y, line := range lines {
				if ansi.StringWidth(line) > size[0] {
					t.Fatalf("line %d exceeds terminal width: %q", y, line)
				}
			}
			clickLabel := func(label string, row int) tea.Cmd {
				t.Helper()
				prefix, _, found := strings.Cut(lines[row], label)
				if !found {
					t.Fatalf("missing %q on row %d:\n%s", label, row, strings.Join(lines, "\n"))
				}
				return click(ansi.StringWidth(prefix)+1, row)
			}
			devices, recent := m.live.devices, m.live.recent
			if !strings.Contains(lines[recent.y+1], "#31") || !strings.Contains(lines[m.height-1], "[? Help]") {
				t.Fatalf("recent row or Help missing:\n%s", strings.Join(lines, "\n"))
			}
			if size[0] >= 112 {
				if !strings.Contains(lines[1], "NPUs") || !strings.Contains(lines[1], "Active jobs") ||
					!strings.Contains(lines[1], "Activity · Last 60s") || !strings.Contains(lines[m.live.usage.y], "Outcomes") {
					t.Fatalf("panes not visible together:\n%s", strings.Join(lines, "\n"))
				}
			}

			if cmd := click(recent.x+3, recent.y+1); cmd == nil || m.archive.detailID != 31 ||
				m.archive.screen != queueScreen {
				t.Fatal("recent row did not open the correct job directly from Live")
			}
			click(2, toolbarRow)
			if m.archive.detailID != 0 || m.archive.screen != queueScreen {
				t.Fatal("closing recent-job details did not return to Live")
			}
			if m.devices.Height() == 1 {
				step(tea.MouseWheelMsg{X: devices.x + 2, Y: devices.tableRow(), Button: tea.MouseWheelDown})
			}
			click(devices.x+2, devices.tableRow()+min(1, m.devices.Height()-1))
			if m.jobsFocused || m.devices.cursor != 1 {
				t.Fatal("device table did not focus card 7")
			}
			if cmd := clickLabel("[Card stats]", devices.y); cmd == nil ||
				m.archive.screen != statsScreen || !m.archive.byCard || m.archive.cardID != 7 {
				t.Fatal("Card stats did not drill in to the selected device")
			}
			click(3, m.height-1)
			if m.archive.screen != queueScreen || m.devices.cursor != 1 {
				t.Fatal("Back to live did not preserve the selected device")
			}
			if cmd := clickLabel("[Full history]", recent.y); cmd == nil ||
				m.archive.screen != historyScreen {
				t.Fatal("Full history button did not open History")
			}
			click(3, m.height-1)
			usageRow := m.height - 1
			if m.live.usage.height != 0 {
				usageRow = m.live.usage.y
			}
			// Focusing a device removes the active-job actions from the footer.
			lines = strings.Split(ansi.Strip(m.View().Content), "\n")
			if cmd := clickLabel("[24h usage]", usageRow); cmd == nil ||
				m.archive.screen != statsScreen || m.archive.byCard || m.archive.days != 1 {
				t.Fatal("24h usage button did not open the correct time window")
			}
		})
	}
}
