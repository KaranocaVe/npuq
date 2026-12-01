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
	dashboardTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	dashboardOK    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("2"))
	dashboardWarn  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3"))
	dashboardMuted = lipgloss.NewStyle().Faint(true)
)

const (
	panelGap    = "  "
	deviceWidth = 30
	sideBySide  = 80
	minWidth    = 48
	minHeight   = 14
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
	styles.Header = styles.Header.Foreground(lipgloss.Color("6"))
	styles.Selected = lipgloss.NewStyle().Reverse(focused).Bold(focused)
	return styles
}

func newDashboardTable(focused bool) dashboardGrid {
	return dashboardGrid{Model: table.New(table.WithStyles(dashboardTableStyles(focused)))}
}

func (m *dashboard) focusJobs(selected bool) {
	if m.jobsFocused != selected {
		m.status = ""
		m.jobsFocused = selected
		m.jobs.SetStyles(dashboardTableStyles(selected))
		m.devices.SetStyles(dashboardTableStyles(!selected))
	}
}

func (m *dashboard) layout() {
	cards, jobs := m.width, m.width
	if m.width >= sideBySide {
		cards, jobs = deviceWidth, m.width-deviceWidth-len(panelGap)
	}
	m.devices.SetColumns([]table.Column{
		{Title: "ID", Width: 2}, {Title: "State", Width: 9},
		{Title: "Health", Width: 6}, {Title: "Job", Width: max(cards-25, 5)},
	})
	m.jobs.SetColumns([]table.Column{
		{Title: "ID", Width: 5}, {Title: "Owner", Width: 9},
		{Title: "State", Width: 9}, {Title: "Cards", Width: max(jobs-41, 7)},
		{Title: "Elapsed", Width: 8},
	})
	m.devices.SetWidth(max(cards, deviceWidth))
	m.jobs.SetWidth(max(jobs, 48))
	for _, grid := range []*dashboardGrid{&m.devices, &m.jobs} {
		grid.SetHeight(max(m.height-12, 3))
		grid.selectIndex(grid.cursor)
	}
	m.logs.SetWidth(max(m.width, 1))
	m.logs.SetHeight(max(m.height-7, 1))
	m.layoutArchive()
}

func (m *dashboard) syncRows() {
	cards := make([]table.Row, 0, len(m.queue.Cards))
	for _, card := range m.queue.Cards {
		job := "—"
		if card.JobID != 0 {
			job = "#" + strconv.FormatInt(card.JobID, 10)
		}
		cards = append(cards, table.Row{strconv.Itoa(card.ID), printable(card.State), printable(card.Health), job})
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
			devices = fmt.Sprintf("%d req.", job.Cards)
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
		jobs = append(jobs, table.Row{strconv.FormatInt(job.ID, 10), printable(job.Owner), printable(job.State), devices, elapsed})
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
	title := dashboardTitle.Render("npuq") + "  Ascend Queue"
	status := "Connecting to " + printable(m.socket)
	if m.err != nil {
		status = dashboardWarn.Render("Disconnected") + "  " + printable(m.err.Error())
	} else if !m.updated.IsZero() {
		if m.stream {
			status = dashboardOK.Render("Live stream") + "  ·  updated " + m.updated.Format("15:04:05")
		} else {
			status = dashboardOK.Render("Polling") + fmt.Sprintf("  %s  ·  every %s", m.updated.Format("15:04:05"), m.interval)
		}
	}
	lines := []string{title, status}
	if m.width < minWidth || m.height < minHeight {
		lines = append(lines, "Enlarge terminal for the dashboard.", "q quit")
	} else if m.queue != nil {
		lines = append(lines, m.toolbar())
		rule := dashboardMuted.Render(strings.Repeat("─", m.width))
		switch {
		case m.confirm != 0:
			lines = append(lines, rule, dashboardWarn.Render(fmt.Sprintf("Cancel job #%d?", m.confirm)), "Enter confirms  ·  Esc keeps the job")
		case m.logJob != 0:
			lines = append(lines, rule, dashboardTitle.Render(fmt.Sprintf("Job #%d · Logs", m.logJob)), m.logs.View(), rule, "Wheel/↑↓ scroll  ·  Esc back  ·  q quit")
		case m.archive.finding:
			lines = append(lines, rule, "Open a job by ID", m.archive.find.View(), m.archive.findError, "Enter opens  ·  Esc back")
		case m.archive.detailID != 0:
			lines = append(lines, rule, dashboardTitle.Render(fmt.Sprintf("Job #%d · Details", m.archive.detailID)), m.archive.detail.View(), rule, "Wheel/↑↓ scroll  ·  Esc back  ·  q quit")
		default:
			lines = append(lines, renderButtons(m.navigation()))
			switch m.archive.screen {
			case historyScreen:
				lines = append(lines, m.historyLines()...)
			case statsScreen:
				if m.archive.byCard {
					lines = append(lines, m.cardStatsLines()...)
				} else {
					lines = append(lines, m.trendLines()...)
				}
			default:
				pool, queue, history := m.summary()
				detail := m.details()
				if m.status != "" {
					detail = m.status
				}
				lines = append(lines, pool, queue, history, rule, m.panels(), rule, detail, "1 Queue · 2 History · 3 Stats · Tab/↑↓ · q quit")
			}
		}
	}
	var output []string
	for _, block := range lines {
		for _, line := range strings.Split(block, "\n") {
			output = append(output, ansi.Truncate(line, m.width, "…"))
		}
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
			label = dashboardMuted.Render(label)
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
		return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(deviceWidth+len(panelGap)).Render(card), jobs)
	}
	if m.jobsFocused {
		return jobs
	}
	return card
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
	history := "24h   History unavailable"
	compact := m.width < sideBySide
	if compact {
		pool = fmt.Sprintf("Pool  %d free / %d reserved / %d ext / %d down / %d excl", free, reserved, external, unavailable, excluded)
	}
	if stats := m.queue.Stats; stats != nil {
		wait := "—"
		if stats.Started > 0 {
			wait = compactDuration(stats.MeanWait)
		}
		if compact {
			history = fmt.Sprintf("24h   %d OK / %d failed / %d other · avg %s", stats.Succeeded, stats.Failed, stats.TimedOut+stats.Cancelled+stats.Lost, wait)
		} else {
			history = fmt.Sprintf("24h   %d OK · %d failed · %d timeout · %d cancelled · %d lost · avg wait %s",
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
