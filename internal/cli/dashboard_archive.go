package cli

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
)

type dashboardScreen int

const (
	queueScreen dashboardScreen = iota
	historyScreen
	statsScreen

	historyFilterRow = 4
	historyPageRow   = 5
	historyFirstRow  = 7
	historyResetRow  = 7
	trendFirstRow    = 6
	archiveRefresh   = 5 * time.Second
)

type archiveView struct {
	screen      dashboardScreen
	grid        dashboardGrid
	page        *api.HistoryPage
	before      []int64
	filter      int
	historyMine bool
	statsMine   bool
	days        int
	trend       *api.OutcomeTrend
	bucket      int
	byCard      bool
	byRuntime   bool
	cards       *api.CardStats
	cardID      int
	request     uint64
	pending     bool
	last        time.Time
	err         error

	finding   bool
	find      textinput.Model
	findError string
	detailID  int64
	detailSeq uint64
	detailJob *api.Job
	detail    viewport.Model
}

type archiveResult struct {
	request uint64
	res     api.Response
	err     error
}

type detailResult struct {
	request uint64
	job     *api.Job
	err     error
}

var historyFilters = [...]struct{ label, state, key string }{
	{"All", "", "a"}, {"OK", api.Succeeded, "s"}, {"Failed", api.Failed, "f"},
	{"Cancel", api.Cancelled, "c"}, {"Timeout", api.TimedOut, "t"}, {"Lost", api.Lost, "x"},
}

func newArchive() archiveView {
	find := textinput.New()
	find.Prompt = "# "
	find.Placeholder = "Job ID"
	find.CharLimit = 19
	find.SetWidth(22)
	detail := viewport.New()
	detail.SoftWrap = true
	return archiveView{grid: newDashboardTable(true), days: 1, bucket: -1, cardID: -1, find: find, detail: detail}
}

func (m dashboard) modalOpen() bool {
	return m.helpOpen || m.logJob != 0 || m.confirm != 0 || m.archive.finding || m.archive.detailID != 0
}

func (m dashboard) navigation() []dashboardButton {
	return []dashboardButton{
		{"Queue", "1", true, m.archive.screen == queueScreen},
		{"History", "2", true, m.archive.screen == historyScreen},
		{"Stats", "3", true, m.archive.screen == statsScreen},
	}
}

func (m dashboard) archiveButtons() []dashboardButton {
	a := m.archive
	switch {
	case a.finding:
		return []dashboardButton{{"Back", "esc", true, false}, {"Open", "enter", true, false}}
	case a.detailID != 0:
		return []dashboardButton{{"Back", "esc", true, false}, {"Logs", "l", a.detailJob != nil && m.canReadJob(*a.detailJob), false}}
	}
	switch a.screen {
	case historyScreen:
		job, ok := m.historyJob()
		return []dashboardButton{
			{"Details", "enter", ok, false}, {"Logs", "l", ok && m.canReadJob(job), false},
			{"Find", "/", true, false}, scopeButton(a.historyMine), {"Refresh", "r", !a.pending, false},
		}
	case statsScreen:
		mode := "By card"
		if a.byCard {
			mode = "Timeline"
		}
		return []dashboardButton{
			{"24h", "d", true, a.days == 1}, {"7d", "w", true, a.days == 7},
			scopeButton(a.statsMine), {"Refresh", "r", !a.pending, false}, {mode, "b", true, false},
		}
	}
	return nil
}

func scopeButton(mine bool) dashboardButton {
	if mine {
		return dashboardButton{"Mine", "m", true, true}
	}
	return dashboardButton{"Everyone", "m", true, false}
}

var historyResetButton = dashboardButton{"Show all", "0", true, false}

func (a archiveView) historyFiltered() bool {
	return a.historyMine || a.filter != 0
}

func (m dashboard) historyButtons() []dashboardButton {
	buttons := make([]dashboardButton, len(historyFilters))
	for i, filter := range historyFilters {
		buttons[i] = dashboardButton{filter.label, filter.key, true, i == m.archive.filter}
	}
	return buttons
}

func (m dashboard) pageButtons() []dashboardButton {
	a := m.archive
	return []dashboardButton{
		{"Prev", "[", len(a.before) > 0, false},
		{"Next", "]", a.page != nil && a.page.NextID != 0, false},
	}
}

func (m dashboard) historyJob() (api.Job, bool) {
	if m.archive.page == nil || m.archive.grid.cursor >= len(m.archive.page.Jobs) {
		return api.Job{}, false
	}
	return m.archive.page.Jobs[m.archive.grid.cursor], true
}

func (m *dashboard) loadArchive(clear bool) tea.Cmd {
	a := &m.archive
	if a.screen == queueScreen {
		return nil
	}
	a.request++
	a.pending, a.err, a.last = true, nil, time.Now()
	var req api.Request
	switch a.screen {
	case historyScreen:
		var before int64
		if n := len(a.before); n > 0 {
			before = a.before[n-1]
		}
		req = api.Request{Op: "history", History: &api.HistoryQuery{Mine: a.historyMine, State: historyFilters[a.filter].state, BeforeID: before}}
		if clear {
			a.page = nil
			a.grid.replace(nil)
		}
	case statsScreen:
		window := &api.StatsWindow{Days: a.days, Mine: a.statsMine}
		if a.byCard {
			req = api.Request{Op: "card-stats", CardStats: window}
		} else {
			req = api.Request{Op: "trend", Trend: window}
		}
		if clear {
			a.trend, a.bucket, a.cards = nil, -1, nil
		}
	}
	ctx, socket, request := m.ctx, m.socket, a.request
	return func() tea.Msg {
		res, err := dashboardCall(ctx, socket, req)
		return archiveResult{request: request, res: res, err: err}
	}
}

func (m dashboard) shouldRefreshArchive() bool {
	a := m.archive
	return m.queue != nil && m.err == nil && !m.modalOpen() && !a.pending &&
		(a.screen == statsScreen || a.screen == historyScreen && len(a.before) == 0) &&
		m.now.Sub(a.last) >= archiveRefresh
}

func (m *dashboard) applyArchive(result archiveResult) {
	a := &m.archive
	if result.request != a.request || !a.pending {
		return
	}
	a.pending, a.err = false, result.err
	switch {
	case a.err == nil && a.screen == historyScreen && result.res.History != nil:
		a.page = result.res.History
		m.syncHistory()
	case a.err == nil && a.screen == statsScreen && a.byCard && result.res.CardStats != nil:
		a.cards = result.res.CardStats
	case a.err == nil && a.screen == statsScreen && !a.byCard && result.res.Trend != nil:
		a.trend = result.res.Trend
		if a.bucket < 0 {
			a.bucket = len(a.trend.Buckets) - 1
		}
		m.selectTrend(a.bucket)
	case a.err == nil:
		a.err = errors.New("scheduler returned no archive data")
	case a.err.Error() == "unknown operation":
		a.err = errors.New("upgrade the scheduler to use this view")
	}
}

func (m *dashboard) selectTrend(index int) {
	if m.archive.trend != nil && len(m.archive.trend.Buckets) > 0 {
		m.archive.bucket = min(max(index, 0), len(m.archive.trend.Buckets)-1)
	}
}

func (m *dashboard) showScreen(screen dashboardScreen) tea.Cmd {
	a := &m.archive
	if a.screen == screen {
		return nil
	}
	a.screen = screen
	if screen == queueScreen {
		a.request++
		a.pending = false
		return nil
	}
	return m.loadArchive(false)
}

func (m *dashboard) openDetail(id int64) tea.Cmd {
	a := &m.archive
	a.detailID, a.detailJob = id, nil
	a.detailSeq++
	a.detail.SetContent("Loading job details…")
	a.detail.GotoTop()
	ctx, socket, request := m.ctx, m.socket, a.detailSeq
	return func() tea.Msg {
		res, err := dashboardCall(ctx, socket, api.Request{Op: "status", JobID: id})
		return detailResult{request: request, job: res.Job, err: err}
	}
}

func (m *dashboard) applyDetail(result detailResult) {
	a := &m.archive
	if a.detailID == 0 || a.detailSeq != result.request {
		return
	}
	switch {
	case result.err != nil:
		a.detail.SetContent(printable(result.err.Error()))
	case result.job == nil:
		a.detail.SetContent("Scheduler returned no job details.")
	default:
		a.detailJob = result.job
		a.detail.SetContent(renderJobDetails(*result.job, m.canReadJob(*result.job)))
	}
}

func (m dashboard) handleArchiveKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	a := &m.archive
	key := msg.String()
	var cmd tea.Cmd
	switch {
	case a.finding:
		switch key {
		case "esc":
			a.finding = false
			a.find.Blur()
		case "enter":
			id, err := strconv.ParseInt(strings.TrimSpace(a.find.Value()), 10, 64)
			if err != nil || id <= 0 {
				a.findError = "Enter a positive numeric job ID."
				break
			}
			a.finding = false
			a.find.Blur()
			cmd = m.openDetail(id)
		default:
			a.findError = ""
			a.find, cmd = a.find.Update(msg)
		}
	case a.detailID != 0:
		switch key {
		case "esc", "backspace":
			a.detailID, a.detailJob = 0, nil
		case "l":
			if job := a.detailJob; job != nil && m.canReadJob(*job) {
				cmd = m.openLogs(*job)
			}
		default:
			a.detail, cmd = a.detail.Update(msg)
		}
	default:
		switch key {
		case "1", "2", "3":
			cmd = m.showScreen(dashboardScreen(key[0] - '1'))
		default:
			switch a.screen {
			case historyScreen:
				cmd = m.handleHistoryKey(key)
			case statsScreen:
				cmd = m.handleStatsKey(key)
			default:
				return m, nil, false
			}
		}
	}
	return m, cmd, true
}

func (m *dashboard) handleHistoryKey(key string) tea.Cmd {
	a := &m.archive
	for i, filter := range historyFilters {
		if key == filter.key {
			if a.filter == i {
				return nil
			}
			a.filter, a.before = i, nil
			return m.loadArchive(true)
		}
	}
	switch key {
	case "esc":
		return m.showScreen(queueScreen)
	case "/":
		a.finding, a.findError = true, ""
		a.find.Reset()
		return a.find.Focus()
	case "enter":
		if job, ok := m.historyJob(); ok {
			return m.openDetail(job.ID)
		}
	case "l":
		if job, ok := m.historyJob(); ok && m.canReadJob(job) {
			return m.openLogs(job)
		}
	case "m":
		a.historyMine, a.before = !a.historyMine, nil
		return m.loadArchive(true)
	case "0":
		if a.historyFiltered() {
			a.historyMine, a.filter, a.before = false, 0, nil
			return m.loadArchive(true)
		}
	case "r":
		if !a.pending {
			return m.loadArchive(false)
		}
	case "[":
		if n := len(a.before); n > 0 {
			a.before = a.before[:n-1]
			return m.loadArchive(true)
		}
	case "]":
		if a.page != nil && a.page.NextID != 0 {
			a.before = append(a.before, a.page.NextID)
			return m.loadArchive(true)
		}
	default:
		moveGrid(&a.grid, key)
	}
	return nil
}

func (m *dashboard) handleStatsKey(key string) tea.Cmd {
	a := &m.archive
	switch key {
	case "esc":
		return m.showScreen(queueScreen)
	case "m":
		a.statsMine = !a.statsMine
		return m.loadArchive(true)
	case "d", "w":
		days := 1
		if key == "w" {
			days = 7
		}
		if a.days != days {
			a.days = days
			return m.loadArchive(true)
		}
	case "r":
		if !a.pending {
			return m.loadArchive(false)
		}
	case "b":
		a.byCard = !a.byCard
		return m.loadArchive(false)
	case "u":
		if a.byCard {
			a.byRuntime = !a.byRuntime
		}
	case "up", "k":
		m.moveStats(-1)
	case "down", "j":
		m.moveStats(1)
	case "pgup":
		if a.byCard {
			m.moveStats(-m.cardChartHeight())
		}
	case "pgdown":
		if a.byCard {
			m.moveStats(m.cardChartHeight())
		}
	}
	return nil
}

func (m dashboard) clickArchive(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if m.archive.screen == statsScreen {
		if msg.X >= m.historyListWidth() {
			return m, nil
		}
		if m.archive.byCard {
			if msg.Y == cardChartOptionsRow {
				return m.clickButtons(msg.X, m.cardChartButton())
			}
			if i := msg.Y - trendFirstRow; i >= 0 {
				cards, _, first, stop := m.cardChartPage()
				if first+i < stop {
					m.archive.cardID = cards[first+i].ID
				}
			}
			return m, nil
		}
		if i := msg.Y - trendFirstRow; m.archive.trend != nil && i >= 0 && i < len(m.archive.trend.Buckets) {
			m.selectTrend(i)
		}
		return m, nil
	}
	if msg.Y == historyResetRow && m.archive.page != nil && len(m.archive.page.Jobs) == 0 && m.archive.historyFiltered() {
		return m.clickButtons(msg.X, []dashboardButton{historyResetButton})
	}
	switch msg.Y {
	case historyFilterRow:
		return m.clickButtons(msg.X, m.historyButtons())
	case historyPageRow:
		return m.clickButtons(msg.X, m.pageButtons())
	default:
		grid := &m.archive.grid
		i := msg.Y - historyFirstRow
		if msg.X < m.historyListWidth() && i >= 0 && i < grid.Height() && grid.first+i < len(grid.rows) {
			grid.selectIndex(grid.first + i)
		}
	}
	return m, nil
}
