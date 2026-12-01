package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	"charm.land/lipgloss/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func (m dashboard) historyListWidth() int {
	if m.hasInspector() {
		return m.width - inspectorWidth - len(panelGap)
	}
	return m.width
}

func (m *dashboard) layoutArchive() {
	a := &m.archive
	width := m.historyListWidth()
	runWidth := min(max(width-44, 4), 6)
	ownerWidth, finishedWidth, idWidth, devicesWidth := min(max(width-35-runWidth, 9), 14), 11, 5, 0
	if width >= 72 {
		ownerWidth, finishedWidth, idWidth, devicesWidth = min(width-63, 21), 16, 8, 9
	}
	columns := []table.Column{
		{Title: "ID", Width: idWidth}, {Title: "Owner", Width: ownerWidth},
		{Title: "Result", Width: 9}, {Title: "Finished", Width: finishedWidth},
		{Title: "Run", Width: runWidth}, {Title: "Devices", Width: devicesWidth},
	}
	a.grid.SetColumns(columns)
	a.grid.SetWidth(max(width, minWidth))
	a.grid.SetHeight(max(m.height-9, 2))
	m.syncHistory()
	a.detail.SetWidth(max(m.width, 1))
	a.detail.SetHeight(max(m.height-7, 1))
}

func (m *dashboard) syncHistory() {
	a := &m.archive
	if a.page == nil {
		a.grid.replace(nil)
		return
	}
	date := "01-02 15:04"
	if m.historyListWidth() >= 72 {
		date = "2006-01-02 15:04"
	}
	rows := make([]table.Row, 0, len(a.page.Jobs))
	for _, job := range a.page.Jobs {
		finished, duration := "—", "—"
		if job.FinishedAt != nil {
			finished = job.FinishedAt.Local().Format(date)
			if job.StartedAt != nil {
				duration = compactDuration(job.FinishedAt.Sub(*job.StartedAt))
			}
		}
		ids := "—"
		if len(job.Devices) != 0 {
			ids = deviceIDs(job.Devices)
		}
		rows = append(rows, table.Row{strconv.FormatInt(job.ID, 10), printable(job.Owner), styledJobState(job.State), finished, duration, ids})
	}
	a.grid.replace(rows)
}

func (m dashboard) historyLines() []string {
	a := m.archive
	pager := renderButtons(m.pageButtons()) + fmt.Sprintf("  Page %d", len(a.before)+1)
	switch {
	case a.err != nil:
		pager += "  ·  " + printable(a.err.Error())
	case a.pending:
		pager += "  ·  Loading…"
	default:
		pager += "  ·  Newest finish first"
	}
	lines := []string{renderButtons(m.historyButtons()), pager}
	if a.page == nil {
		return lines
	}
	job, ok := m.historyJob()
	if !ok {
		if a.historyFiltered() {
			return append(lines, "No finished jobs match these filters.", renderButtons([]dashboardButton{historyResetButton})+"  0 clears filters")
		}
		return append(lines, "No finished jobs yet.", "/ Find by ID  ·  r Refresh")
	}
	ended := ""
	if job.ExitCode != nil {
		ended = fmt.Sprintf(" · exit %d", *job.ExitCode)
	}
	list := a.grid.View()
	if m.hasInspector() {
		preview := append([]string{dashboardTitle.Render(" Selected job")}, jobPreview(job, m.canReadJob(job))...)
		for i, line := range preview {
			preview[i] = ansi.Truncate(line, inspectorWidth, "…")
		}
		list = joinDashboardColumns(list, strings.Join(preview, "\n"), m.historyListWidth(), " │")
	}
	return append(lines, list, joinDashboardLine(
		fmt.Sprintf("Job #%d · %s · %s%s", job.ID, printable(job.Owner), printable(job.State), ended),
		fmt.Sprintf("%d/%d on page", a.grid.cursor+1, len(a.page.Jobs)), m.width))
}

func renderJobDetails(job api.Job, canRead bool) string {
	lines := []string{
		"State       " + printable(job.State),
		"Owner       " + printable(job.Owner),
		"Submitted   " + job.SubmittedAt.Local().Format(time.DateTime),
	}
	if job.StartedAt != nil {
		lines = append(lines, "Started     "+job.StartedAt.Local().Format(time.DateTime))
	}
	if job.FinishedAt != nil {
		lines = append(lines, "Finished    "+job.FinishedAt.Local().Format(time.DateTime))
		if job.StartedAt != nil {
			lines = append(lines, "Runtime     "+compactDuration(job.FinishedAt.Sub(*job.StartedAt)))
		}
	}
	if job.ExitCode != nil {
		lines = append(lines, fmt.Sprintf("Exit code   %d", *job.ExitCode))
	}
	if len(job.Devices) > 0 {
		lines = append(lines, "Devices     "+deviceIDs(job.Devices))
	} else if len(job.Requested) > 0 {
		lines = append(lines, "Requested   "+deviceIDs(job.Requested))
	} else if job.Cards > 0 {
		lines = append(lines, fmt.Sprintf("Requested   %d device(s)", job.Cards))
	}
	if job.WaitReason != "" {
		lines = append(lines, "Waiting     "+printable(job.WaitReason))
	}
	if canRead {
		if job.Message != "" {
			lines = append(lines, "", printable(job.Message))
		}
		if spec := job.Spec; spec != nil {
			args := make([]string, len(spec.Argv))
			for i, arg := range spec.Argv {
				args[i] = strconv.Quote(printable(arg))
			}
			lines = append(lines, "", "Directory   "+printable(spec.Dir), "Command     "+strings.Join(args, " "))
		}
	} else {
		lines = append(lines, "", "Command and logs are visible to the owner and root.")
	}
	return strings.Join(lines, "\n")
}

var trendLegend = [...]struct {
	glyph, label string
	style        lipgloss.Style
}{
	{"█", "OK", dashboardOK},
	{"▓", "Failed", lipgloss.NewStyle().Foreground(lipgloss.Color("203"))},
	{"▒", "Cancel", lipgloss.NewStyle().Foreground(lipgloss.Color("80"))},
	{"░", "Timeout", dashboardWarn},
	{"▏", "Lost", lipgloss.NewStyle().Foreground(lipgloss.Color("176"))},
}

func trendCounts(c api.OutcomeCounts) [5]int {
	return [5]int{c.Succeeded, c.Failed, c.Cancelled, c.TimedOut, c.Lost}
}

func trendTotal(c api.OutcomeCounts) int {
	return c.Succeeded + c.Failed + c.Cancelled + c.TimedOut + c.Lost
}

func trendBar(c api.OutcomeCounts, peak, width int) string {
	var bar strings.Builder
	var cumulative, prior int
	for i, count := range trendCounts(c) {
		cumulative += count
		end := int(math.Round(float64(cumulative) / float64(max(peak, 1)) * float64(width)))
		if end > prior {
			bar.WriteString(trendLegend[i].style.Render(strings.Repeat(trendLegend[i].glyph, end-prior)))
		}
		prior = end
	}
	if prior == 0 && cumulative > 0 {
		bar.WriteString("·")
	}
	return bar.String()
}

func renderTrendLegend() string {
	var legend []string
	for _, item := range trendLegend {
		legend = append(legend, item.style.Render(item.glyph)+" "+item.label)
	}
	return strings.Join(legend, "  ")
}

func (m dashboard) trendChartPage() (first, stop int) {
	count := len(m.archive.trend.Buckets)
	height := max(m.height-trendFirstRow-2, 1)
	first = min(max(m.archive.bucket-height+1, 0), max(count-height, 0))
	return first, min(first+height, count)
}

func (m dashboard) trendLines() []string {
	a := m.archive
	hours := 4
	if a.days == 7 {
		hours = 24
	}
	title := fmt.Sprintf("Finished jobs · %dh buckets · local time", hours)
	if a.err != nil {
		return []string{title, printable(a.err.Error())}
	}
	if a.trend == nil || len(a.trend.Buckets) == 0 {
		return []string{title, "Loading stats…"}
	}
	lines := []string{title, renderTrendLegend()}
	peak, sum := 0, 0
	for _, bucket := range a.trend.Buckets {
		total := trendTotal(bucket.OutcomeCounts)
		peak = max(peak, total)
		sum += total
	}
	width := min(48, max(m.historyListWidth()-19-len(strconv.Itoa(peak)), 1))
	first, stop := m.trendChartPage()
	for i := first; i < stop; i++ {
		bucket := a.trend.Buckets[i]
		start, end := bucket.Start.Local(), bucket.End.Local()
		label := start.Format("02 15:04") + "–" + end.Format("15:04")
		if a.days == 7 {
			label = start.Format("Jan 02 15:04")
		}
		mark := "  "
		if i == a.bucket {
			mark = dashboardTitle.Render("▸ ")
		}
		bar := trendBar(bucket.OutcomeCounts, peak, width)
		if bar == "" {
			bar = dashboardMuted.Render("—")
		}
		padding := strings.Repeat(" ", width-ansi.StringWidth(bar))
		lines = append(lines, fmt.Sprintf("%s%-14s %s%s %*d", mark, label, bar, padding, len(strconv.Itoa(peak)), trendTotal(bucket.OutcomeCounts)))
	}
	if peak == 0 {
		return append(lines, "No finished jobs in this window.")
	}
	if !m.hasInspector() && a.bucket >= 0 && a.bucket < len(a.trend.Buckets) {
		c := a.trend.Buckets[a.bucket].OutcomeCounts
		lines = append(lines, fmt.Sprintf("OK %d · Fail %d · Can %d · Time %d · Lost %d", c.Succeeded, c.Failed, c.Cancelled, c.TimedOut, c.Lost))
	}
	return append(lines, fmt.Sprintf("%d jobs in window · Click/↑↓ to inspect", sum))
}
