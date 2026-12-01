package cli

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

const cardChartOptionsRow = 4

func (m dashboard) cardChartButton() []dashboardButton {
	label := "Show runtime"
	if m.archive.byRuntime {
		label = "Show jobs"
	}
	return []dashboardButton{{label, "u", true, false}}
}

func (m dashboard) cardChartHeight() int {
	return max(m.height-trendFirstRow-2, 1)
}

func (m dashboard) cardChartPage() (cards []api.DeviceStats, selected, first, stop int) {
	if m.archive.cards == nil || m.archive.err != nil {
		return nil, 0, 0, 0
	}
	byID := make(map[int]api.DeviceStats)
	if m.queue != nil {
		for _, card := range m.queue.Cards {
			byID[card.ID] = api.DeviceStats{ID: card.ID}
		}
	}
	for _, card := range m.archive.cards.Devices {
		byID[card.ID] = card
	}
	for _, card := range byID {
		cards = append(cards, card)
	}
	slices.SortFunc(cards, func(a, b api.DeviceStats) int { return cmp.Compare(a.ID, b.ID) })
	for i, card := range cards {
		if card.ID == m.archive.cardID {
			selected = i
			break
		}
	}
	height := m.cardChartHeight()
	first = min(max(selected-height/2, 0), max(len(cards)-height, 0))
	return cards, selected, first, min(first+height, len(cards))
}

func (m *dashboard) moveStats(delta int) {
	if !m.archive.byCard {
		m.selectTrend(m.archive.bucket + delta)
		return
	}
	cards, selected, _, _ := m.cardChartPage()
	if len(cards) != 0 {
		m.archive.cardID = cards[min(max(selected+delta, 0), len(cards)-1)].ID
	}
}

func runtimeBar(runtime, window time.Duration, width int) string {
	length := int(math.Round(float64(runtime) / float64(window) * float64(width)))
	if runtime > 0 && length == 0 {
		return "·"
	}
	return dashboardTitle.Render(strings.Repeat("█", min(max(length, 0), width)))
}

func (m dashboard) cardStatsLines() []string {
	a := m.archive
	title := "Finished jobs by card"
	legend := renderTrendLegend()
	if a.byRuntime {
		title = "Runtime by card"
		legend = "█ Scheduled runtime · full bar = full window"
	}
	lines := []string{renderButtons(m.cardChartButton()) + "  " + title, legend}
	if a.err != nil {
		return append(lines, printable(a.err.Error()))
	}
	if a.cards == nil {
		return append(lines, "Loading card stats…")
	}
	cards, selected, first, stop := m.cardChartPage()
	if len(cards) == 0 {
		return append(lines, "No device records in this window.")
	}
	peak := 0
	labelWidth, valueWidth := len("NPU 0"), ansi.StringWidth("0 jobs · 0s")
	window := time.Duration(a.days) * 24 * time.Hour
	cardValue := func(card api.DeviceStats) string {
		return fmt.Sprintf("%d jobs · %s", trendTotal(card.OutcomeCounts), compactDuration(card.Runtime))
	}
	for _, card := range cards {
		peak = max(peak, trendTotal(card.OutcomeCounts))
		labelWidth = max(labelWidth, len(fmt.Sprintf("NPU %d", card.ID)))
		valueWidth = max(valueWidth, ansi.StringWidth(cardValue(card)))
	}
	width := min(48, max(m.historyListWidth()-labelWidth-valueWidth-4, 1))
	for i := first; i < stop; i++ {
		card := cards[i]
		mark := "  "
		if i == selected {
			mark = dashboardTitle.Render("▸ ")
		}
		bar := trendBar(card.OutcomeCounts, peak, width)
		if a.byRuntime {
			bar = runtimeBar(card.Runtime, window, width)
		}
		if bar == "" {
			bar = dashboardMuted.Render("—")
		}
		padding := strings.Repeat(" ", width-ansi.StringWidth(bar))
		lines = append(lines, fmt.Sprintf("%s%-*s %s%s %s", mark, labelWidth, fmt.Sprintf("NPU %d", card.ID), bar, padding, cardValue(card)))
	}
	if m.hasInspector() {
		return lines
	}
	c := cards[selected]
	share := float64(c.Runtime) / float64(window) * 100
	return append(lines, fmt.Sprintf("OK %d · Fail %d · Can %d · Time %d · Lost %d", c.Succeeded, c.Failed, c.Cancelled, c.TimedOut, c.Lost),
		fmt.Sprintf("NPU %d · %.1f%% of window · %d/%d cards", c.ID, share, selected+1, len(cards)))
}

func (m dashboard) statsInspector() string {
	if !m.hasInspector() || m.archive.err != nil {
		return ""
	}
	a := m.archive
	var counts api.OutcomeCounts
	var lines []string
	if a.byCard {
		cards, selected, _, _ := m.cardChartPage()
		if len(cards) == 0 {
			return ""
		}
		card := cards[selected]
		counts = card.OutcomeCounts
		ratio := float64(card.Runtime) / float64(time.Duration(a.days)*24*time.Hour)
		lines = []string{
			dashboardTitle.Render(fmt.Sprintf(" NPU %d · %d/%d", card.ID, selected+1, len(cards))),
			fmt.Sprintf(" Scheduled   %s", compactDuration(card.Runtime)),
			fmt.Sprintf(" %5.1f%%     %s", 100*ratio, miniMeter(ratio, 14)),
		}
	} else {
		if a.trend == nil || a.bucket < 0 || a.bucket >= len(a.trend.Buckets) {
			return ""
		}
		bucket := a.trend.Buckets[a.bucket]
		counts = bucket.OutcomeCounts
		lines = []string{
			dashboardTitle.Render(" Selected window"),
			" " + bucket.Start.Local().Format("Jan 02 15:04") + " → " + bucket.End.Local().Format("Jan 02 15:04"),
		}
	}
	lines = append(lines, "", fmt.Sprintf(" Finished jobs    %d", trendTotal(counts)))
	for i, count := range trendCounts(counts) {
		item := trendLegend[i]
		lines = append(lines, fmt.Sprintf(" %s %-11s %d", item.style.Render(item.glyph), item.label, count))
	}
	return strings.Join(lines, "\n")
}
