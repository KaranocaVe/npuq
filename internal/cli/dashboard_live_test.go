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
	for _, size := range [][2]int{{126, 27}, {48, 14}} {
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
			view := strings.Split(ansi.Strip(m.View().Content), "\n")
			if len(view) != m.height || strings.Contains(view[1], "[Queue]") ||
				!strings.Contains(view[deviceStripRow], "[Card stats]") ||
				!strings.Contains(view[m.recentStart()], "[Full history]") ||
				!strings.Contains(view[m.recentStart()+1], "#31") ||
				!strings.Contains(view[m.height-1], "[? Help]") {
				t.Fatalf("wrong live layout:\n%s", strings.Join(view, "\n"))
			}

			if cmd := click(3, m.recentStart()+1); cmd == nil || m.archive.detailID != 31 ||
				m.archive.screen != queueScreen {
				t.Fatal("recent row did not open the correct job directly from Live")
			}
			click(2, toolbarRow)
			if m.archive.detailID != 0 || m.archive.screen != queueScreen {
				t.Fatal("closing recent-job details did not return to Live")
			}
			click(10, deviceStripRow)
			if m.jobsFocused || m.devices.cursor != 1 {
				t.Fatal("device strip did not focus card 7")
			}
			if cmd := click(m.width-5, deviceStripRow); cmd == nil ||
				m.archive.screen != statsScreen || !m.archive.byCard || m.archive.cardID != 7 {
				t.Fatal("Card stats did not drill in to the selected device")
			}
			click(3, m.height-1)
			if m.archive.screen != queueScreen || m.devices.cursor != 1 {
				t.Fatal("Back to live did not preserve the selected device")
			}
			if cmd := click(m.width-5, m.recentStart()); cmd == nil ||
				m.archive.screen != historyScreen {
				t.Fatal("Full history button did not open History")
			}
			click(3, m.height-1)
			if cmd := click(3, queueUsageRow); cmd == nil ||
				m.archive.screen != statsScreen || m.archive.byCard || m.archive.days != 1 {
				t.Fatal("24h usage button did not open the correct time window")
			}
		})
	}
}
