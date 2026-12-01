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

const recentLimit = 8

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

func buttonWidth(button dashboardButton) int { return ansi.StringWidth(button.label) + 2 }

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
	buttons = append(buttons, dashboardButton{"Refresh", "r", !m.refreshing, false})
	if m.live.usage.height == 0 {
		buttons = append(buttons, usageButton)
	}
	return buttons
}

func (m dashboard) dashboardFooter() string {
	left := renderButtons(m.footerButtons())
	right := renderButtons([]dashboardButton{helpButton})
	hint := "Tab focus · ↑↓ select"
	switch m.archive.screen {
	case historyScreen:
		hint = "↑↓ select · Enter details · [ ] page"
	case statsScreen:
		hint = "↑↓ inspect · b view · u metric"
	}
	available := m.width - ansi.StringWidth(left) - ansi.StringWidth(right) - 3
	if ansi.StringWidth(hint) > available && m.archive.screen == queueScreen {
		hint = "Tab · ↑↓"
	}
	if ansi.StringWidth(hint) <= available {
		left += "  " + dashboardMuted.Render(hint)
	}
	return joinDashboardLine(left, right, m.width)
}

func (m dashboard) liveLines() []string {
	panes := m.live
	canvas := make([]string, m.height-2)
	pool, jobs := m.liveSummary()
	panes.devices.draw(canvas, fmt.Sprintf("NPUs · %d", len(m.queue.Cards)), !m.jobsFocused, &cardStatsButton,
		liveTable(panes.devices, m.devices, pool, "No devices detected."))
	panes.selection.draw(canvas, "Selection", false, nil, m.selectionLines(panes.selection.bodyHeight()))
	panes.jobs.draw(canvas, fmt.Sprintf("Active jobs · %d", len(m.queue.Jobs)), m.jobsFocused, nil,
		liveTable(panes.jobs, m.jobs, jobs, "No active jobs."))
	recentTitle := "Recent jobs"
	if m.recent.loaded && m.recent.failed {
		recentTitle = "Recent · stale"
	}
	panes.recent.draw(canvas, recentTitle, false, &historyButton, m.recentLines(panes.recent.bodyHeight()))
	if panes.activity.height != 0 {
		panes.activity.draw(canvas, "Activity · Last 60s", false, nil,
			m.activityLines(panes.activity.bodyWidth(), panes.activity.bodyHeight()))
	}
	panes.usage.draw(canvas, "Outcomes", false, &usageButton,
		m.usageLines(panes.usage.bodyWidth(), panes.usage.bodyHeight()))
	detail := m.status
	if detail == "" {
		detail = m.details()
	}
	detail = " " + detail
	if panes.usage.height == 0 && m.width >= 80 {
		detail = joinDashboardLine(detail, m.usageSummary(), m.width)
	}
	canvas[len(canvas)-1] = detail
	return canvas
}

func liveTable(pane livePane, grid dashboardGrid, summary, empty string) []string {
	lines := make([]string, pane.bodyHeight())
	if len(grid.rows) == 0 {
		lines[0] = dashboardMuted.Render(" " + empty)
	} else {
		copy(lines, strings.Split(grid.View(), "\n"))
	}
	if pane.hasSummary() {
		lines[len(lines)-1] = dashboardMuted.Render(" " + summary)
	}
	return lines
}

func (m dashboard) usageSummary() string {
	if stats := m.queue.Stats; stats != nil {
		return fmt.Sprintf("%d OK · %d failed · avg wait %s", stats.Succeeded, stats.Failed, meanWait(stats))
	}
	return "24h outcomes unavailable"
}

func meanWait(stats *api.QueueStats) string {
	if stats.Started == 0 {
		return "—"
	}
	return compactDuration(stats.MeanWait)
}

func (m dashboard) usageLines(width, height int) []string {
	if height == 0 {
		return nil
	}
	stats := m.queue.Stats
	if stats == nil {
		return []string{" 24h outcomes unavailable"}
	}
	counts := trendCounts(api.OutcomeCounts{
		Succeeded: stats.Succeeded, Failed: stats.Failed, Cancelled: stats.Cancelled,
		TimedOut: stats.TimedOut, Lost: stats.Lost,
	})
	if height < 6 {
		return []string{
			" " + m.usageSummary(),
			fmt.Sprintf(" %d cancelled · %d timeout · %d lost", stats.Cancelled, stats.TimedOut, stats.Lost),
		}
	}
	peak := max(1, counts[0], counts[1], counts[2], counts[3], counts[4])
	bars := make([]string, 0, 6)
	for i, count := range counts {
		label := fmt.Sprintf(" %-7s %5d ", trendLegend[i].label, count)
		barWidth := width - ansi.StringWidth(label) - 1
		bars = append(bars, label+meter(float64(count)/float64(peak), barWidth, trendLegend[i].style))
	}
	return append(bars, " Avg wait  "+meanWait(stats))
}

func (m dashboard) recentLines(height int) []string {
	var lines []string
	switch {
	case len(m.recent.jobs) > 0:
		for _, job := range m.recent.jobs[:min(len(m.recent.jobs), height)] {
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
