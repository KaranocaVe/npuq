package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

var (
	dashboardTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("80"))
	dashboardOK    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("114"))
	dashboardWarn  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("222"))
	dashboardMuted = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	dashboardAlert = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203"))
)

const (
	panelGap       = "  "
	deviceWidth    = 30
	inspectorWidth = 31
	sideBySide     = 80
	minWidth       = 48
	minHeight      = 14
)

func newDashboard(socket string, interval time.Duration) dashboard {
	m := dashboard{socket: socket, interval: interval,
		jobsFocused: true, devices: newDashboardTable(false), jobs: newDashboardTable(true), logs: viewport.New()}
	m.archive = newArchive()
	m.layout()
	return m
}

func dashboardTableStyles(focused bool) table.Styles {
	styles := table.DefaultStyles()
	styles.Header = styles.Header.Foreground(lipgloss.Color("80")).Bold(true)
	styles.Selected = lipgloss.NewStyle().Reverse(focused).Bold(focused)
	return styles
}

func newDashboardTable(focused bool) dashboardGrid {
	return dashboardGrid{Model: table.New(table.WithStyles(dashboardTableStyles(focused))), focused: focused}
}

func (m *dashboard) focusJobs(selected bool) {
	if m.jobsFocused != selected {
		m.status = ""
		m.jobsFocused = selected
		m.jobs.focused, m.devices.focused = selected, !selected
		m.jobs.SetStyles(dashboardTableStyles(selected))
		m.devices.SetStyles(dashboardTableStyles(!selected))
		m.jobs.selectIndex(m.jobs.cursor)
		m.devices.selectIndex(m.devices.cursor)
	}
}

func (m dashboard) hasInspector() bool { return m.width >= 92 && m.height >= 18 }

func (m dashboard) hasQueueInspector() bool { return m.width >= 117 && m.height >= 18 }

func (m dashboard) cardTableWidth() int {
	if m.width < sideBySide {
		return m.width
	}
	if m.hasQueueInspector() {
		return 42
	}
	return deviceWidth
}

func (m *dashboard) layout() {
	cards, jobs := m.cardTableWidth(), m.width
	if m.width >= sideBySide {
		jobs -= cards + len(panelGap)
	}
	if m.hasQueueInspector() {
		jobs -= inspectorWidth + len(panelGap)
	}
	showTelemetry := cards >= 42
	m.devices.SetColumns([]table.Column{
		{Title: "NPU", Width: 3}, {Title: "State", Width: 9},
		{Title: "Job", Width: 5}, {Title: "Core", Width: ifWidth(showTelemetry, 4)},
		{Title: "HBM", Width: ifWidth(showTelemetry, 4)}, {Title: "Temp", Width: ifWidth(showTelemetry, 5)},
		{Title: "Health", Width: ifWidth(!showTelemetry, 5)},
	})
	m.jobs.SetColumns([]table.Column{
		{Title: "ID", Width: 5}, {Title: "Owner", Width: max(7, jobs-33)},
		{Title: "State", Width: 8}, {Title: "Cards", Width: 5}, {Title: "Time", Width: 5},
	})
	m.devices.SetWidth(max(cards, 1))
	m.jobs.SetWidth(max(jobs, 1))
	for _, grid := range []*dashboardGrid{&m.devices, &m.jobs} {
		grid.SetHeight(max(m.recentStart()-panelRow-2, 3))
		grid.selectIndex(grid.cursor)
	}
	m.logs.SetWidth(max(m.width, 1))
	m.logs.SetHeight(max(m.height-7, 1))
	m.layoutArchive()
}

func ifWidth(visible bool, width int) int {
	if visible {
		return width
	}
	return 0
}

func (m *dashboard) syncRows() {
	cards := make([]table.Row, 0, len(m.queue.Cards))
	for _, card := range m.queue.Cards {
		job := "—"
		if card.JobID != 0 {
			job = "#" + strconv.FormatInt(card.JobID, 10)
		}
		core, hbm, temp := "—", "—", "—"
		if sample := card.Telemetry; sample != nil {
			if sample.CorePercent != nil {
				core = fmt.Sprintf("%d%%", *sample.CorePercent)
			}
			if sample.HBM != nil && sample.HBM.TotalMiB > 0 {
				hbm = fmt.Sprintf("%.0f%%", 100*float64(sample.HBM.UsedMiB)/float64(sample.HBM.TotalMiB))
			}
			if sample.Temperature != nil {
				temp = fmt.Sprintf("%d°C", *sample.Temperature)
			}
		}
		cards = append(cards, table.Row{strconv.Itoa(card.ID), styledDeviceState(card.State), job, core, hbm, temp, printable(card.Health)})
	}
	jobs := make([]table.Row, 0, len(m.queue.Jobs))
	for _, job := range m.queue.Jobs {
		devices := "—"
		switch {
		case len(job.Devices) > 0:
			devices = deviceIDs(job.Devices)
		case len(job.Requested) > 0:
			devices = deviceIDs(job.Requested)
		case job.Cards > 0:
			devices = fmt.Sprintf("%d any", job.Cards)
		}
		start := job.SubmittedAt
		if job.StartedAt != nil {
			start = *job.StartedAt
		}
		end := m.now
		if job.FinishedAt != nil {
			end = *job.FinishedAt
		}
		elapsed := "—"
		if !start.IsZero() {
			elapsed = compactDuration(end.Sub(start))
		}
		jobs = append(jobs, table.Row{strconv.FormatInt(job.ID, 10), printable(job.Owner), styledJobState(job.State), devices, elapsed})
	}
	m.devices.replace(cards)
	m.jobs.replace(jobs)
}

func (m dashboard) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	return view
}

func (m dashboard) render() string {
	if m.height < 1 || m.width < 1 {
		return ""
	}
	title := dashboardTitle.Reverse(true).Render(" npuq ")
	status := "Connecting to " + printable(m.socket)
	if m.err != nil {
		status = dashboardWarn.Render("Disconnected") + "  " + printable(m.err.Error())
	} else if !m.updated.IsZero() {
		if m.stream {
			status = dashboardOK.Render("● Live stream") + "  " + m.updated.Format("15:04:05")
		} else {
			status = dashboardOK.Render("Polling") + fmt.Sprintf("  %s  ·  every %s", m.updated.Format("15:04:05"), m.interval)
		}
	}
	if m.width >= 64 {
		title += "  Ascend Queue"
	}
	lines := []string{joinDashboardLine(title, status, m.width)}
	footer := ""
	if m.width < minWidth || m.height < minHeight {
		lines = append(lines, "Enlarge terminal for the dashboard.", "q quit")
	} else if m.queue != nil {
		rule := dashboardMuted.Render(strings.Repeat("─", m.width))
		switch {
		case m.modalOpen():
			lines = append(lines, "", m.toolbar())
		case m.archive.screen == queueScreen:
			lines = append(lines, m.queueLines()...)
			footer = m.dashboardFooter()
		default:
			heading := "Job history"
			if m.archive.screen == statsScreen {
				heading = "Usage"
			}
			lines = append(lines, dashboardTitle.Render(heading), m.toolbar(), rule)
			footer = m.dashboardFooter()
		}
		switch {
		case m.helpOpen:
			lines = append(lines, rule)
			lines = append(lines, m.helpLines()...)
		case m.confirm != 0:
			lines = append(lines, rule, dashboardWarn.Render(fmt.Sprintf("Cancel job #%d?", m.confirm)), "Enter confirms  ·  Esc keeps the job")
		case m.logJob != 0:
			lines = append(lines, rule, dashboardTitle.Render(fmt.Sprintf("Job #%d · Logs", m.logJob)), m.logs.View(), rule, "Wheel/↑↓ scroll  ·  Esc back  ·  q quit")
		case m.archive.finding:
			lines = append(lines, rule, "Open a job by ID", m.archive.find.View(), m.archive.findError, "Enter opens  ·  Esc back")
		case m.archive.detailID != 0:
			lines = append(lines, rule, dashboardTitle.Render(fmt.Sprintf("Job #%d · Details", m.archive.detailID)), m.archive.detail.View(), rule, "Wheel/↑↓ scroll  ·  Esc back  ·  q quit")
		default:
			switch m.archive.screen {
			case historyScreen:
				lines = append(lines, m.historyLines()...)
			case statsScreen:
				stats := m.trendLines()
				if m.archive.byCard {
					stats = m.cardStatsLines()
				}
				if preview := m.statsInspector(); preview != "" {
					stats = []string{joinDashboardColumns(strings.Join(stats, "\n"), preview, m.historyListWidth(), " │")}
				}
				lines = append(lines, stats...)
			}
		}
	}
	var output []string
	for _, block := range lines {
		for _, line := range strings.Split(block, "\n") {
			output = append(output, ansi.Truncate(line, m.width, "…"))
		}
	}
	if footer != "" {
		output = output[:min(len(output), m.height-1)]
		for len(output) < m.height-1 {
			output = append(output, "")
		}
		output = append(output, ansi.Truncate(footer, m.width, "…"))
	}
	return strings.Join(output[:min(m.height, len(output))], "\n")
}

func (m dashboard) toolbar() string {
	return renderButtons(m.buttons())
}

func renderButtons(buttons []dashboardButton) string {
	var labels []string
	for _, button := range buttons {
		label := "[" + button.label + "]"
		switch {
		case button.selected:
			label = dashboardTitle.Reverse(true).Render(label)
		case !button.enabled:
			label = dashboardMuted.Faint(true).Render(label)
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, " ")
}

func (m dashboard) panels() string {
	cardTitle := panelTitle("Devices", len(m.queue.Cards), !m.jobsFocused)
	jobTitle := panelTitle("Jobs", len(m.queue.Jobs), m.jobsFocused)
	card := cardTitle + "\n" + m.devices.View()
	jobs := jobTitle + "\n" + m.jobs.View()
	if len(m.queue.Jobs) == 0 {
		jobs = jobTitle + "\n" + dashboardMuted.Render("  No active jobs.")
	}
	if m.width >= sideBySide {
		body := joinDashboardColumns(card, jobs, m.cardTableWidth(), "  ")
		if m.hasQueueInspector() {
			body = joinDashboardColumns(body, m.queueInspector(), m.width-inspectorWidth-len(panelGap), " │")
		}
		return body
	}
	if m.jobsFocused {
		return m.withPanelAction(jobs)
	}
	return m.withPanelAction(card)
}

func (m dashboard) withPanelAction(panel string) string {
	title, body, _ := strings.Cut(panel, "\n")
	return joinDashboardLine(title, renderButtons([]dashboardButton{m.focusButton()}), m.width) + "\n" + body
}

func panelTitle(label string, count int, focused bool) string {
	title := fmt.Sprintf("%s · %d", label, count)
	if focused {
		return dashboardTitle.Render("▸ " + title)
	}
	return "  " + title
}

func (m dashboard) details() string {
	if m.jobsFocused {
		if i := m.jobs.cursor; i >= 0 && i < len(m.queue.Jobs) {
			job := m.queue.Jobs[i]
			detail := fmt.Sprintf("Job #%d · %s · %s", job.ID, printable(job.Owner), printable(job.State))
			if job.WaitReason != "" {
				detail += " · " + printable(job.WaitReason)
			}
			return detail
		}
		return "No active jobs."
	}
	if i := m.devices.cursor; i >= 0 && i < len(m.queue.Cards) {
		card := m.queue.Cards[i]
		state := printable(card.State)
		if card.JobID != 0 {
			state = fmt.Sprintf("reserved by job #%d", card.JobID)
		}
		if card.BackgroundProcesses > 0 {
			state += fmt.Sprintf(" · allowed background: %d", card.BackgroundProcesses)
		}
		return fmt.Sprintf("Device %d · %s", card.ID, state)
	}
	return "No devices."
}

func (m dashboard) summary() (string, string, string) {
	var free, reserved, external, unavailable, excluded int
	for _, card := range m.queue.Cards {
		switch card.State {
		case "free":
			free++
		case "reserved":
			reserved++
		case "external":
			external++
		case "excluded":
			excluded++
		default:
			unavailable++
		}
	}
	var queued, running, starting int
	var oldest time.Duration
	for _, job := range m.queue.Jobs {
		switch job.State {
		case api.Queued:
			queued++
			if !job.SubmittedAt.IsZero() {
				oldest = max(oldest, m.now.Sub(job.SubmittedAt))
			}
		case api.Running:
			running++
		case api.Starting:
			starting++
		}
	}
	pool := fmt.Sprintf("Pool  %d free · %d reserved · %d external · %d unavailable · %d excluded", free, reserved, external, unavailable, excluded)
	live := fmt.Sprintf("Jobs  %d running · %d starting · %d queued", running, starting, queued)
	if queued > 0 {
		live += " · oldest " + compactDuration(oldest)
	}
	history := "24h outcomes unavailable"
	compact := m.width < sideBySide
	if compact {
		parts := []string{fmt.Sprintf("%d free", free), fmt.Sprintf("%d reserved", reserved)}
		for _, item := range []struct {
			count int
			label string
		}{{external, "ext"}, {unavailable, "down"}, {excluded, "excl"}} {
			if item.count > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", item.count, item.label))
			}
		}
		pool = "Pool  " + strings.Join(parts, " · ")
	}
	if stats := m.queue.Stats; stats != nil {
		wait := "—"
		if stats.Started > 0 {
			wait = compactDuration(stats.MeanWait)
		}
		if compact {
			history = fmt.Sprintf("%d OK · %d fail · %d other · avg %s", stats.Succeeded, stats.Failed, stats.TimedOut+stats.Cancelled+stats.Lost, wait)
		} else {
			history = fmt.Sprintf("%d OK · %d failed · %d timeout · %d cancelled · %d lost · avg wait %s",
				stats.Succeeded, stats.Failed, stats.TimedOut, stats.Cancelled, stats.Lost, wait)
		}
	}
	return pool, live, history
}

func compactDuration(duration time.Duration) string {
	secs := int64(max(duration, 0).Round(time.Second) / time.Second)
	switch {
	case secs >= 86400:
		return fmt.Sprintf("%dd%dh", secs/86400, secs%86400/3600)
	case secs >= 3600:
		return fmt.Sprintf("%dh%dm", secs/3600, secs%3600/60)
	case secs >= 60:
		return fmt.Sprintf("%dm%ds", secs/60, secs%60)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}

func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
}
