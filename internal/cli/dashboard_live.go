package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

const recentLimit = 4

var (
	cardStatsButton = dashboardButton{"Card stats", "p", true, false}
	usageButton     = dashboardButton{"24h usage", "s", true, false}
	historyButton   = dashboardButton{"Full history", "h", true, false}
	helpButton      = dashboardButton{"? Help", "?", true, false}
)

type recentHistory struct {
	jobs                    []api.Job
	last                    time.Time
	pending, loaded, failed bool
}

type recentResult struct {
	jobs []api.Job
	err  error
}

func (m dashboard) shouldRefreshRecent() bool {
	return m.queue != nil && m.err == nil && !m.modalOpen() && m.archive.screen == queueScreen &&
		!m.recent.pending && m.now.Sub(m.recent.last) >= archiveRefresh
}

func (m *dashboard) loadRecent() tea.Cmd {
	m.recent.pending, m.recent.last = true, m.now
	ctx, socket := m.ctx, m.socket
	return func() tea.Msg {
		req := api.Request{Op: "history", History: &api.HistoryQuery{Limit: recentLimit}}
		res, err := dashboardCall(ctx, socket, req)
		if err != nil {
			return recentResult{err: err}
		}
		if res.History == nil {
			return recentResult{err: errors.New("scheduler returned no recent history")}
		}
		return recentResult{jobs: res.History.Jobs}
	}
}

func (m dashboard) recentRows() int  { return min(recentLimit, max(1, (m.height-12)/3)) }
func (m dashboard) recentStart() int { return m.height - m.recentRows() - 2 }

func buttonWidth(button dashboardButton) int { return ansi.StringWidth(button.label) + 2 }

func (m dashboard) focusButton() dashboardButton {
	if m.jobsFocused {
		return dashboardButton{"Devices", "left", true, false}
	}
	return dashboardButton{"Active jobs", "right", true, false}
}

func (m dashboard) footerButtons() []dashboardButton {
	if m.archive.screen != queueScreen {
		return []dashboardButton{{"Back to live", "1", true, false}}
	}
	var buttons []dashboardButton
	if job, selected := m.selectedJob(); selected {
		canRead := m.canReadJob(job)
		buttons = append(buttons,
			dashboardButton{"Logs", "l", canRead, false},
			dashboardButton{"Cancel", "c", canRead && !api.Terminal(job.State) && !m.actionPending, false})
	}
	return append(buttons, dashboardButton{"Refresh", "r", !m.refreshing, false})
}

func (m dashboard) dashboardFooter() string {
	left := renderButtons(m.footerButtons())
	right := renderButtons([]dashboardButton{helpButton})
	if m.width >= 68 {
		hint := "Tab focus · ↑↓ select"
		switch m.archive.screen {
		case historyScreen:
			hint = "↑↓ select · Enter details · [ ] page"
		case statsScreen:
			hint = "↑↓ inspect · b view · u metric"
		}
		left += "  " + dashboardMuted.Render(hint)
	}
	return joinDashboardLine(left, right, m.width)
}

func (m dashboard) deviceStripWidth() int { return m.width - buttonWidth(cardStatsButton) - 1 }

func (m dashboard) queueLines() []string {
	pool, jobs, usage := m.summary()
	lines := []string{
		joinDashboardLine(m.deviceStrip(m.deviceStripWidth()), renderButtons([]dashboardButton{cardStatsButton}), m.width),
		pool,
		jobs,
		renderButtons([]dashboardButton{usageButton}) + "  " + usage,
		dashboardMuted.Render(strings.Repeat("─", m.width)),
	}
	body := strings.Split(m.panels(), "\n")
	bodyHeight := m.recentStart() - panelRow - 1
	lines = append(lines, body[:min(len(body), bodyHeight)]...)
	for len(lines) < m.recentStart()-2 { // The header is rendered by the caller.
		lines = append(lines, "")
	}
	detail := m.details()
	if m.status != "" {
		detail = m.status
	}
	lines = append(lines, detail)
	return append(lines, m.recentLines()...)
}

func (m dashboard) recentLines() []string {
	title := dashboardTitle.Render("Recent jobs")
	if m.recent.loaded && m.recent.failed {
		title += dashboardMuted.Render("  ·  last available")
	}
	lines := []string{joinDashboardLine(title, renderButtons([]dashboardButton{historyButton}), m.width)}
	switch {
	case len(m.recent.jobs) > 0:
		for _, job := range m.recent.jobs[:min(len(m.recent.jobs), m.recentRows())] {
			ended := "—"
			if job.FinishedAt != nil {
				ended = job.FinishedAt.Local().Format("15:04")
			}
			owner := ansi.Truncate(printable(job.Owner), 11, "…")
			lines = append(lines, fmt.Sprintf(" › #%-6d %s  %s  %s", job.ID, ended, owner, styledJobState(job.State)))
		}
	case m.recent.failed:
		lines = append(lines, dashboardMuted.Render(" Recent history unavailable"))
	case m.recent.loaded:
		lines = append(lines, dashboardMuted.Render(" No finished jobs yet"))
	default:
		lines = append(lines, dashboardMuted.Render(" Loading recent jobs…"))
	}
	return lines
}
