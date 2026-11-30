package cli

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
)

const (
	toolbarRow    = 2
	panelRow      = 7
	firstTableRow = panelRow + 2
)

type dashboardGrid struct {
	table.Model
	rows          []table.Row
	first, cursor int
}

func (g *dashboardGrid) replace(rows []table.Row) {
	var id string
	if g.cursor < len(g.rows) {
		id = g.rows[g.cursor][0]
	}
	g.rows = rows
	for i, row := range rows {
		if row[0] == id {
			g.cursor = i
			break
		}
	}
	g.selectIndex(g.cursor)
}

func (g *dashboardGrid) selectIndex(i int) {
	g.cursor = min(max(i, 0), max(len(g.rows)-1, 0))
	height := max(g.Height(), 1)
	g.first = min(max(g.first, g.cursor-height+1), g.cursor, max(len(g.rows)-height, 0))
	g.SetRows(g.rows[g.first:min(g.first+height, len(g.rows))])
	if len(g.rows) > 0 {
		g.SetCursor(g.cursor - g.first)
	}
}

func (m *dashboard) activeGrid() *dashboardGrid {
	if m.jobsFocused {
		return &m.jobs
	}
	return &m.devices
}

type dashboardButton struct {
	label, key        string
	enabled, selected bool
}

func (m dashboard) buttons() []dashboardButton {
	if m.confirm != 0 {
		return []dashboardButton{{"Keep job", "esc", true, false}, {"Confirm cancel", "y", !m.actionPending, false}}
	}
	if m.logJob != 0 {
		return []dashboardButton{{"Back", "esc", true, false}, {"Refresh logs", "r", !m.logPending, false}}
	}
	job, selected := m.selectedJob()
	canRead := selected && (m.uid == 0 || job.UID == m.uid)
	return []dashboardButton{
		{"Devices", "left", true, !m.jobsFocused},
		{"Jobs", "right", true, m.jobsFocused},
		{"Logs", "l", canRead, false},
		{"Cancel", "c", canRead && !api.Terminal(job.State) && !m.actionPending, false},
		{"Refresh", "r", !m.refreshing, false},
	}
}

func (m dashboard) selectedJob() (api.Job, bool) {
	if !m.jobsFocused || m.queue == nil || m.jobs.cursor >= len(m.queue.Jobs) {
		return api.Job{}, false
	}
	return m.queue.Jobs[m.jobs.cursor], true
}

func (m dashboard) action(op string, id int64, tail int) tea.Cmd {
	return func() tea.Msg {
		res, err := dashboardCall(m.ctx, m.socket, api.Request{Op: op, JobID: id, Tail: tail})
		return actionResult{op: op, id: id, res: res, err: err}
	}
}

func (m *dashboard) refreshLogs() tea.Cmd {
	if m.logJob == 0 || m.logPending {
		return nil
	}
	m.logPending = true
	return m.action("logs", m.logJob, 120)
}

func (m *dashboard) actionResult(result actionResult) {
	switch result.op {
	case "cancel":
		m.actionPending = false
		if result.err != nil {
			m.status = printable(result.err.Error())
		} else {
			m.status = fmt.Sprintf("Cancellation requested for job #%d", result.id)
		}
	case "logs":
		m.logPending = false
		if m.logJob != result.id {
			return
		}
		text := result.res.Log
		if result.err != nil {
			text = result.err.Error()
		} else if text == "" {
			text = "No output yet."
		}
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		for i := range lines {
			lines[i] = printable(lines[i])
		}
		if result.res.Truncated {
			lines = append([]string{"… earlier output omitted"}, lines...)
		}
		atBottom := m.logs.AtBottom()
		m.logs.SetContentLines(lines)
		if atBottom {
			m.logs.GotoBottom()
		}
	}
}

func (m dashboard) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "q" || key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.confirm != 0 {
		switch key {
		case "esc", "n":
			m.confirm = 0
		case "y", "enter":
			job := m.confirm
			m.confirm, m.actionPending = 0, true
			return m, m.action("cancel", job, 0)
		}
		return m, nil
	}
	if m.logJob != 0 {
		switch key {
		case "esc", "backspace":
			m.logJob = 0
		case "r":
			return m, m.refreshLogs()
		default:
			var cmd tea.Cmd
			m.logs, cmd = m.logs.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	switch key {
	case "tab", "shift+tab":
		m.focusJobs(!m.jobsFocused)
	case "left":
		m.focusJobs(false)
	case "right":
		m.focusJobs(true)
	case "r":
		if m.refreshing {
			return m, nil
		}
		m.refreshing = true
		return m, func() tea.Msg {
			at := time.Now()
			q, err := fetchQueue(m.ctx, m.socket)
			return manualUpdate{queue: q, at: at, err: err}
		}
	case "l", "enter":
		if job, ok := m.selectedJob(); ok {
			if m.uid != 0 && m.uid != job.UID {
				m.status = "Job logs are available to the owner and root."
			} else {
				m.logJob = job.ID
				m.logs.GotoTop()
				m.logs.SetContent("Loading job output…")
				return m, m.refreshLogs()
			}
		}
	case "c":
		if job, ok := m.selectedJob(); ok && !api.Terminal(job.State) && !m.actionPending {
			if m.uid != 0 && m.uid != job.UID {
				m.status = "Cancellation is available to the job owner and root."
			} else {
				m.confirm = job.ID
			}
		}
	default:
		grid := m.activeGrid()
		n := grid.cursor
		switch key {
		case "down", "j":
			n++
		case "up", "k":
			n--
		case "pgdown":
			n += grid.Height()
		case "pgup":
			n -= grid.Height()
		case "end":
			n = len(grid.rows) - 1
		case "home":
			n = 0
		default:
			return m, nil
		}
		grid.selectIndex(n)
		m.status = ""
	}
	return m, nil
}

func (m dashboard) handleClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft || m.queue == nil || m.width < minWidth || m.height < minHeight {
		return m, nil
	}
	if msg.Y == toolbarRow {
		x := 0
		for _, button := range m.buttons() {
			width := len(button.label) + 2
			if msg.X >= x && msg.X < x+width && button.enabled {
				return m.handleKey(dashboardKey(button.key))
			}
			x += width + 1
		}
	}
	if m.logJob != 0 || m.confirm != 0 || msg.Y < panelRow {
		return m, nil
	}
	if m.width >= sideBySide {
		m.focusJobs(msg.X >= deviceWidth+len(panelGap))
	}
	grid := m.activeGrid()
	i := msg.Y - firstTableRow
	if i >= 0 && i < grid.Height() && grid.first+i < len(grid.rows) {
		grid.selectIndex(grid.first + i)
		m.status = ""
	}
	return m, nil
}

func dashboardKey(key string) tea.KeyPressMsg {
	switch key {
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	default:
		return tea.KeyPressMsg{Code: rune(key[0]), Text: key}
	}
}

func (m *dashboard) handleWheel(msg tea.MouseWheelMsg) {
	if m.confirm != 0 || m.queue == nil || m.width < minWidth || m.height < minHeight || msg.Y < panelRow && m.logJob == 0 {
		return
	}
	scroll := 3
	switch msg.Button {
	case tea.MouseWheelUp:
		scroll = -3
	case tea.MouseWheelDown:
	default:
		return
	}
	if m.logJob != 0 {
		if msg.Y < 5 || msg.Y >= 5+m.logs.Height() {
			return
		}
		if scroll < 0 {
			m.logs.ScrollUp(-scroll)
		} else {
			m.logs.ScrollDown(scroll)
		}
		return
	}
	if msg.Y >= firstTableRow+m.activeGrid().Height() {
		return
	}
	if m.width >= sideBySide {
		m.focusJobs(msg.X >= deviceWidth+len(panelGap))
	}
	grid := m.activeGrid()
	grid.selectIndex(grid.cursor + scroll)
	m.status = ""
}
