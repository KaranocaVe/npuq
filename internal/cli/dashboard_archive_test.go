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

func TestHistoryMouseFiltersPagesAndDetails(t *testing.T) {
	m := sizedDashboard(80, 16)
	m.uid = 1000
	var model tea.Model = m
	step := func(msg tea.Msg) tea.Cmd {
		t.Helper()
		var cmd tea.Cmd
		model, cmd = model.Update(msg)
		m = model.(dashboard)
		return cmd
	}
	click := func(x, y int) tea.Cmd {
		return step(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	}

	step(queueUpdate{queue: &api.Queue{}, at: time.Now(), stream: true})
	if cmd := click(m.live.recent.buttonX(historyButton)+1, m.live.recent.y); cmd == nil || m.archive.screen != historyScreen {
		t.Fatal("mouse did not open History")
	}
	prior := m.archive.request
	if cmd := click(13, historyFilterRow); cmd == nil || historyFilters[m.archive.filter].state != api.Failed {
		t.Fatal("mouse did not filter to failed jobs")
	}
	step(archiveResult{request: prior, res: api.Response{History: &api.HistoryPage{Jobs: []api.Job{{ID: 99}}}}})
	if m.archive.page != nil || !m.archive.pending {
		t.Fatal("stale response replaced active filter")
	}

	page := &api.HistoryPage{NextID: 12, Jobs: []api.Job{
		{ID: 13, UID: 2000, Owner: "other", State: api.Failed},
		{ID: 12, UID: 1000, Owner: "self", State: api.Failed},
	}}
	step(archiveResult{request: m.archive.request, res: api.Response{History: page}})
	if click(12, toolbarRow) != nil || m.logJob != 0 {
		t.Fatal("mouse opened another user's logs")
	}
	click(5, historyFirstRow+1)
	if click(3, toolbarRow) == nil || m.archive.detailID != 12 {
		t.Fatal("mouse did not open details for selected job")
	}
	job := page.Jobs[1]
	job.Message = "test reason"
	step(detailResult{request: m.archive.detailSeq, job: &job})
	if content := ansi.Strip(m.View().Content); !strings.Contains(content, "test reason") {
		t.Fatalf("missing details: %s", content)
	}
	if click(9, toolbarRow) == nil || m.logJob != 12 || m.logFollow {
		t.Fatal("mouse did not open terminal job logs")
	}
	click(2, toolbarRow)
	if m.logJob != 0 || m.archive.detailID != 12 {
		t.Fatal("closing logs did not return to job details")
	}
	click(2, toolbarRow)
	if click(9, historyPageRow) == nil || len(m.archive.before) != 1 || m.archive.before[0] != 12 {
		t.Fatal("mouse did not navigate to the next page")
	}
	if click(4, historyPageRow) == nil || len(m.archive.before) != 0 {
		t.Fatal("mouse did not navigate back to page one")
	}

	step(dashboardKey("/"))
	step(tea.PasteMsg{Content: "420"})
	if step(dashboardKey("enter")) == nil || m.archive.detailID != 420 {
		t.Fatal("find did not open a pasted job ID")
	}
	step(detailResult{request: m.archive.detailSeq, err: errors.New("job not found")})
	if !strings.Contains(ansi.Strip(m.View().Content), "job not found") {
		t.Fatal("find did not show an unknown job")
	}
}

func TestStatsMouseSelectAndNarrowLayout(t *testing.T) {
	m := sizedDashboard(48, 14)
	var model tea.Model = m
	step := func(msg tea.Msg) {
		model, _ = model.Update(msg)
		m = model.(dashboard)
	}
	click := func(x, y int) {
		step(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	}
	step(queueUpdate{queue: &api.Queue{}, at: time.Now(), stream: true})
	click(buttonWidth(dashboardButton{label: "Refresh"})+2, m.height-1)
	click(8, toolbarRow)
	if m.archive.screen != statsScreen || m.archive.days != 7 {
		t.Fatal("mouse did not select the week chart")
	}
	trend := &api.OutcomeTrend{Buckets: make([]api.OutcomeBucket, 7)}
	for i := range trend.Buckets {
		from := time.Now().Add(time.Duration(i-7) * 24 * time.Hour)
		trend.Buckets[i] = api.OutcomeBucket{Start: from, End: from.Add(24 * time.Hour)}
	}
	trend.Buckets[1].OutcomeCounts = api.OutcomeCounts{Succeeded: 2, Failed: 1}
	step(archiveResult{request: m.archive.request, res: api.Response{Trend: trend}})
	first, _ := m.trendChartPage()
	click(8, trendFirstRow+1-first)
	content := ansi.Strip(m.View().Content)
	for _, want := range []string{"24h buckets", "█", "▓", "OK 2 · Fail 1", "▸"} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q: %s", want, content)
		}
	}
	if m.archive.bucket != 1 || len(strings.Split(content, "\n")) > 14 {
		t.Fatalf("incorrect selection or layout: %s", content)
	}
	step(dashboardKey("2"))
	finish := time.Now()
	step(archiveResult{request: m.archive.request, res: api.Response{History: &api.HistoryPage{
		Jobs: []api.Job{{ID: 31, UID: 2000, Owner: "fixture", State: api.Succeeded, FinishedAt: &finish}},
	}}})
	step(tea.WindowSizeMsg{Width: 100, Height: 24})
	step(tea.WindowSizeMsg{Width: 48, Height: 14})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Job #31") {
		t.Fatalf("selection disappeared on resize: %s", got)
	}
}

func TestArchiveRefreshesOnlyVisibleCurrentData(t *testing.T) {
	m := sizedDashboard(80, 24)
	m.queue = &api.Queue{}
	m.archive.screen = historyScreen
	m.now = time.Now()
	m.archive.last = m.now.Add(-archiveRefresh)
	if !m.shouldRefreshArchive() {
		t.Fatal("newest history page does not auto-refresh")
	}
	m.archive.before = []int64{31}
	if m.shouldRefreshArchive() {
		t.Fatal("auto-refresh would update a page the user is inspecting")
	}
	m.archive.screen = statsScreen
	if !m.shouldRefreshArchive() {
		t.Fatal("stats do not auto-refresh")
	}
	m.archive.detailID = 31
	if m.shouldRefreshArchive() {
		t.Fatal("auto-refresh did not pause while a modal is open")
	}
}

func TestCardStatsMouseScrollAndMetric(t *testing.T) {
	m := sizedDashboard(48, 14)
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
	q := &api.Queue{}
	for i := range 8 {
		q.Cards = append(q.Cards, api.Card{ID: i})
	}
	step(queueUpdate{queue: q, at: time.Now(), stream: true})
	click(buttonWidth(dashboardButton{label: "Refresh"})+2, m.height-1)
	prior := m.archive.request
	if click(35, toolbarRow) == nil || !m.archive.byCard {
		t.Fatal("mouse did not open card stats")
	}
	step(archiveResult{request: prior, res: api.Response{Trend: &api.OutcomeTrend{}}})
	stats := &api.CardStats{Devices: []api.DeviceStats{
		{ID: 7, Runtime: 12 * time.Hour, OutcomeCounts: api.OutcomeCounts{Succeeded: 2, Failed: 1}},
	}}
	step(archiveResult{request: m.archive.request, res: api.Response{CardStats: stats}})
	if content := ansi.Strip(m.View().Content); !strings.Contains(content, "NPU 0") || !strings.Contains(content, "0 jobs · 0s") {
		t.Fatalf("idle card absent: %s", content)
	}
	step(tea.KeyPressMsg{Code: tea.KeyPgDown})
	for i := 0; i < 2; i++ {
		step(tea.MouseWheelMsg{X: 5, Y: trendFirstRow, Button: tea.MouseWheelDown})
	}
	if m.archive.cardID != 7 {
		t.Fatal("wheel and page-down did not reach card 7")
	}
	click(3, cardChartOptionsRow)
	content := ansi.Strip(m.View().Content)
	for _, want := range []string{"Runtime by card", "NPU 7", "3 jobs · 12h0m", "OK 2 · Fail 1", "50.0% of window"} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q: %s", want, content)
		}
	}
	_, _, first, _ := m.cardChartPage()
	click(4, trendFirstRow)
	if m.archive.cardID != first {
		t.Fatalf("click did not select the first displayed card (%d)", first)
	}
	if click(15, toolbarRow) == nil || !m.archive.statsMine || !m.archive.byCard || m.archive.cards != nil {
		t.Fatal("scope change did not reload card stats")
	}
}

func TestHistoryAndStatsScopesAreIndependent(t *testing.T) {
	m := sizedDashboard(48, 14)
	m.queue = &api.Queue{}
	var model tea.Model = m
	step := func(msg tea.Msg) tea.Cmd {
		var cmd tea.Cmd
		model, cmd = model.Update(msg)
		m = model.(dashboard)
		return cmd
	}
	key := func(key string) tea.Cmd {
		return step(dashboardKey(key))
	}
	historyReply := func(page *api.HistoryPage) {
		step(archiveResult{request: m.archive.request, res: api.Response{History: page}})
	}

	key("2")
	historyReply(&api.HistoryPage{NextID: 30, Jobs: []api.Job{{ID: 30, UID: 1001, Owner: "bubu", State: api.Failed}}})
	key("]")
	oldPage := &api.HistoryPage{Jobs: []api.Job{{ID: 20, UID: 1001, Owner: "bubu", State: api.Failed}}}
	historyReply(oldPage)
	key("3")
	key("b")
	key("m")
	key("2")
	if !m.archive.statsMine || m.archive.historyMine || m.archive.page != oldPage || len(m.archive.before) != 1 {
		t.Fatalf("Stats scope changed the History filters or page: %s", ansi.Strip(m.View().Content))
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Job #20") {
		t.Fatal("returning from Stats hid history rows")
	}

	key("m")
	key("f")
	historyReply(&api.HistoryPage{})
	if content := ansi.Strip(m.View().Content); !strings.Contains(content, "[Show all]") {
		t.Fatalf("empty filtered history has no reset button: %s", content)
	}
	if cmd := step(tea.MouseClickMsg{X: 2, Y: historyResetRow, Button: tea.MouseLeft}); cmd == nil ||
		m.archive.historyFiltered() || len(m.archive.before) != 0 || !m.archive.statsMine {
		t.Fatal("Show all did not reset only the History filters")
	}
	historyReply(&api.HistoryPage{Jobs: []api.Job{{ID: 30, UID: 1001, State: api.Failed}}})
	if content := ansi.Strip(m.View().Content); !strings.Contains(content, "[Everyone]") || !strings.Contains(content, "Job #30") {
		t.Fatalf("history rows did not return after clearing filters: %s", content)
	}
}
