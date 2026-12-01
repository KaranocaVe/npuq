package cli

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

const toolbarRow = 2

type dashboardGrid struct {
	table.Model
	rows          []table.Row
	first, cursor int
	focused       bool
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
	visible := g.rows[g.first:min(g.first+height, len(g.rows))]
	cursor := g.cursor - g.first
	if g.focused && len(visible) > 0 {
		// Restore a single inverse highlight across the selected row, including colored cells.
		visible = append([]table.Row(nil), visible...)
		row := make(table.Row, len(visible[cursor]))
		for i, cell := range visible[cursor] {
			row[i] = ansi.Strip(cell)
		}
		visible[cursor] = row
	}
	g.SetRows(visible)
	if len(visible) > 0 {
		g.SetCursor(cursor)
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
	if m.helpOpen {
		return []dashboardButton{{"Back", "esc", true, false}}
	}
	if m.confirm != 0 {
		return []dashboardButton{{"Keep job", "esc", true, false}, {"Confirm cancel", "y", !m.actionPending, false}}
	}
	if m.logJob != 0 {
		return []dashboardButton{{"Back", "esc", true, false}, {"Refresh logs", "r", !m.logPending, false}}
	}
	return m.archiveButtons()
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
		return actionResult{op: op, id: id, request: m.logRequest, res: res, err: err}
	}
}

func (m *dashboard) refreshLogs() tea.Cmd {
	if m.logJob == 0 || m.logPending {
		return nil
	}
	m.logPending = true
	m.logRequest++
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
		if m.logJob != result.id || m.logRequest != result.request {
			return
		}
		m.logPending = false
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
	if key == "ctrl+c" || key == "q" && !m.archive.finding {
		return m, tea.Quit
	}
	if m.helpOpen {
		if key == "esc" || key == "?" {
			m.helpOpen = false
		}
		return m, nil
	}
	if key == "?" && !m.modalOpen() {
		m.helpOpen = true
		return m, nil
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
			m.logJob, m.logPending = 0, false
		case "r":
			return m, m.refreshLogs()
		default:
			var cmd tea.Cmd
			m.logs, cmd = m.logs.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	if model, cmd, handled := m.handleArchiveKey(msg); handled {
		return model, cmd
	}
	switch key {
	case "h":
		cmd := m.showScreen(historyScreen)
		return m, cmd
	case "o":
		if len(m.recent.jobs) != 0 {
			cmd := m.openDetail(m.recent.jobs[0].ID)
			return m, cmd
		}
	case "p":
		m.archive.byCard = true
		if m.queue != nil && m.devices.cursor < len(m.queue.Cards) {
			m.archive.cardID = m.queue.Cards[m.devices.cursor].ID
		}
		cmd := m.showScreen(statsScreen)
		return m, cmd
	case "s":
		m.archive.byCard = false
		if m.archive.days != 1 {
			m.archive.days = 1
			m.archive.trend, m.archive.cards, m.archive.bucket = nil, nil, -1
		}
		cmd := m.showScreen(statsScreen)
		return m, cmd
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
			if !m.canReadJob(job) {
				m.status = "Job logs are available to the owner and root."
			} else {
				cmd := m.openLogs(job)
				return m, cmd
			}
		}
	case "c":
		if job, ok := m.selectedJob(); ok && !api.Terminal(job.State) && !m.actionPending {
			if !m.canReadJob(job) {
				m.status = "Cancellation is available to the job owner and root."
			} else {
				m.confirm = job.ID
			}
		}
	default:
		if moveGrid(m.activeGrid(), key) {
			m.status = ""
		}
	}
	return m, nil
}

func moveGrid(grid *dashboardGrid, key string) bool {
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
		return false
	}
	grid.selectIndex(n)
	return true
}

func (m dashboard) handleClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft || m.queue == nil || m.width < minWidth || m.height < minHeight {
		return m, nil
	}
	if m.modalOpen() {
		if msg.Y == toolbarRow {
			return m.clickButtons(msg.X, m.buttons())
		}
		return m, nil
	}
	if msg.Y == m.height-1 {
		if msg.X >= m.width-buttonWidth(helpButton) {
			return m.clickButtons(msg.X-m.width+buttonWidth(helpButton), []dashboardButton{helpButton})
		}
		return m.clickButtons(msg.X, m.footerButtons())
	}
	if m.archive.screen != queueScreen {
		if msg.Y == toolbarRow {
			return m.clickButtons(msg.X, m.buttons())
		}
		return m.clickArchive(msg)
	}
	return m.clickLive(msg.X, msg.Y)
}

func (m dashboard) clickLive(x, y int) (tea.Model, tea.Cmd) {
	devices, recent, usage := m.live.devices, m.live.recent, m.live.usage
	switch {
	case y == devices.y && devices.contains(x, y) && x >= devices.buttonX(cardStatsButton):
		return m.clickButtons(x-devices.buttonX(cardStatsButton), []dashboardButton{cardStatsButton})
	case recent.contains(x, y):
		if y == recent.y {
			return m.clickButtons(x-recent.buttonX(historyButton), []dashboardButton{historyButton})
		}
		if i := y - recent.y - 1; i < len(m.recent.jobs) {
			cmd := m.openDetail(m.recent.jobs[i].ID)
			return m, cmd
		}
	case y == usage.y && usage.contains(x, y):
		return m.clickButtons(x-usage.buttonX(usageButton), []dashboardButton{usageButton})
	default:
		if pane, jobs := m.liveTableAt(x, y); pane.height != 0 {
			m.focusJobs(jobs)
			grid := m.activeGrid()
			if i := y - pane.tableRow(); i >= 0 && i < grid.Height() && grid.first+i < len(grid.rows) {
				grid.selectIndex(grid.first + i)
				m.status = ""
			}
		}
	}
	return m, nil
}

func (m dashboard) liveTableAt(x, y int) (livePane, bool) {
	if m.live.devices.contains(x, y) {
		return m.live.devices, false
	}
	if m.live.jobs.contains(x, y) {
		return m.live.jobs, true
	}
	return livePane{}, false
}

func (m dashboard) clickButtons(x int, buttons []dashboardButton) (tea.Model, tea.Cmd) {
	for _, button := range buttons {
		width := buttonWidth(button)
		if x >= 0 && x < width && button.enabled {
			return m.handleKey(dashboardKey(button.key))
		}
		x -= width + 1
	}
	return m, nil
}

func (m dashboard) canReadJob(job api.Job) bool {
	return m.uid == 0 || job.UID == m.uid
}

func (m *dashboard) openLogs(job api.Job) tea.Cmd {
	m.logJob, m.logFollow = job.ID, !api.Terminal(job.State)
	m.logs.GotoTop()
	m.logs.SetContent("Loading job output…")
	return m.refreshLogs()
}

func dashboardKey(key string) tea.KeyPressMsg {
	switch key {
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	default:
		return tea.KeyPressMsg{Code: rune(key[0]), Text: key}
	}
}

func (m *dashboard) handleWheel(msg tea.MouseWheelMsg) {
	if m.confirm != 0 || m.helpOpen || m.queue == nil || m.width < minWidth || m.height < minHeight {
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
	switch {
	case m.logJob != 0:
		scrollDashboardViewport(&m.logs, msg.Y, scroll)
		return
	case m.archive.finding:
		return
	case m.archive.detailID != 0:
		scrollDashboardViewport(&m.archive.detail, msg.Y, scroll)
		return
	case m.archive.screen == historyScreen:
		grid := &m.archive.grid
		if msg.Y >= historyFirstRow && msg.Y < historyFirstRow+grid.Height() {
			grid.selectIndex(grid.cursor + scroll)
		}
		return
	case m.archive.screen == statsScreen:
		if msg.Y >= trendFirstRow && msg.X < m.historyListWidth() {
			m.moveStats(scroll / 3)
		}
		return
	}
	pane, jobs := m.liveTableAt(msg.X, msg.Y)
	if pane.height == 0 {
		return
	}
	grid := &m.devices
	if jobs {
		grid = &m.jobs
	}
	if row := msg.Y - pane.tableRow(); row >= 0 && row < grid.Height() {
		m.focusJobs(jobs)
		grid.selectIndex(grid.cursor + scroll)
		m.status = ""
	}
}

func scrollDashboardViewport(view *viewport.Model, y, scroll int) {
	if y < 5 || y >= 5+view.Height() {
		return
	}
	if scroll < 0 {
		view.ScrollUp(-scroll)
	} else {
		view.ScrollDown(scroll)
	}
}
