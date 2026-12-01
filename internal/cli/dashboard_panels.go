package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func joinDashboardLine(left, right string, width int) string {
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap >= 1 {
		return left + strings.Repeat(" ", gap) + right
	}
	return left + "  " + right
}

func joinDashboardColumns(left, right string, width int, separator string) string {
	lines := strings.Split(left, "\n")
	side := strings.Split(right, "\n")
	for len(lines) < len(side) {
		lines = append(lines, "")
	}
	for i, line := range lines {
		line = ansi.Truncate(line, width, "…")
		suffix := ""
		if i < len(side) {
			suffix = side[i]
		}
		lines[i] = line + strings.Repeat(" ", width-ansi.StringWidth(line)) + dashboardMuted.Render(separator) + suffix
	}
	return strings.Join(lines, "\n")
}

func (m dashboard) navigationBar() string {
	return joinDashboardLine(renderButtons(m.navigation()), "[? Help]", m.width)
}

func (m dashboard) dashboardFooter() string {
	hints := "↑↓ Select   Tab Focus   l Logs"
	switch m.archive.screen {
	case historyScreen:
		hints = "↑↓ Select   ↵ Details   [ ] Page"
	case statsScreen:
		hints = "↑↓ Inspect   b View"
		if m.archive.byCard {
			hints += "   u Metric"
		}
	}
	return joinDashboardLine(dashboardMuted.Render(hints), dashboardMuted.Render("? Help   q Quit"), m.width)
}

func (m dashboard) helpLines() []string {
	lines := []string{
		dashboardTitle.Render("Keyboard shortcuts"),
		"",
		"1 / 2 / 3   Queue / History / Stats",
		"↑ / ↓       Select a row or bar",
		"r           Refresh current view",
	}
	switch m.archive.screen {
	case queueScreen:
		lines = append(lines, "Tab         Switch devices and jobs", "l           Open job logs", "c           Request job cancellation")
	case historyScreen:
		lines = append(lines, "Enter / l   Job details / logs", "[ / ]       Previous / next page", "/ / 0       Find by ID / clear filters", "m           Everyone / Mine")
	case statsScreen:
		lines = append(lines, "b           Timeline / per-card statistics", "u           Jobs / runtime in per-card view", "d / w       Last 24 hours / last 7 days", "m           Everyone / Mine")
	}
	return append(lines, "", "Esc         Close help")
}

const deviceStripTitle = " NPU  "

func deviceMark(state string) string {
	switch state {
	case "free":
		return dashboardOK.Render("○")
	case "reserved":
		return dashboardTitle.Render("●")
	case "external":
		return dashboardWarn.Render("◆")
	case "excluded":
		return dashboardMuted.Render("–")
	default:
		return dashboardAlert.Render("!")
	}
}

func styledDeviceState(state string) string {
	label := printable(state)
	switch state {
	case "free":
		return dashboardOK.Render(label)
	case "reserved":
		return dashboardTitle.Render(label)
	case "external":
		return dashboardWarn.Render(label)
	case "excluded":
		return dashboardMuted.Render(label)
	default:
		return dashboardAlert.Render(label)
	}
}

func deviceChip(card api.Card) string { return fmt.Sprintf("%d%s ", card.ID, deviceMark(card.State)) }

func (m dashboard) deviceStrip() string {
	line := dashboardTitle.Render(deviceStripTitle)
	used := len(deviceStripTitle)
	for i, card := range m.queue.Cards {
		chip := deviceChip(card)
		width := ansi.StringWidth(chip)
		if used+width > m.width {
			return line + "…"
		}
		if !m.jobsFocused && m.devices.cursor == i {
			chip = dashboardTitle.Reverse(true).Render(ansi.Strip(chip))
		}
		line += chip
		used += width
	}
	legend := "  ○ free  ● reserved  ◆ external  ! unavailable"
	if used+ansi.StringWidth(legend) <= m.width {
		line += dashboardMuted.Render(legend)
	}
	return line
}

func (m *dashboard) clickDeviceStrip(x int) {
	x -= len(deviceStripTitle)
	if x < 0 {
		return
	}
	for i, card := range m.queue.Cards {
		width := ansi.StringWidth(deviceChip(card))
		if x+len(deviceStripTitle) < m.width && x < width {
			m.focusJobs(false)
			m.devices.selectIndex(i)
			return
		}
		x -= width
	}
}

type activitySample struct {
	at               time.Time
	reserved, queued int
	corePercent      map[int]int
}

const activityWindow = 60 * time.Second

func (m *dashboard) recordActivity() {
	for len(m.activity) > 0 && m.now.Sub(m.activity[0].at) >= activityWindow {
		m.activity = m.activity[1:]
	}
	if m.queue == nil || m.err != nil {
		return
	}
	sample := activitySample{at: m.now}
	for _, card := range m.queue.Cards {
		if card.State == "reserved" {
			sample.reserved++
		}
		if t := card.Telemetry; t != nil && t.CorePercent != nil {
			if sample.corePercent == nil {
				sample.corePercent = make(map[int]int)
			}
			sample.corePercent[card.ID] = *t.CorePercent
		}
	}
	for _, job := range m.queue.Jobs {
		if job.State == api.Queued {
			sample.queued++
		}
	}
	m.activity = append(m.activity, sample)
}

func (m dashboard) activityLines() []string {
	const width = 26
	values := [width]activitySample{}
	waitingMax := 0
	for _, sample := range m.activity {
		i := width - 1 - int(m.now.Sub(sample.at)*width/activityWindow)
		if i >= 0 && i < width {
			values[i] = sample
			waitingMax = max(waitingMax, sample.queued)
		}
	}
	blocks := []rune("▁▂▃▄▅▆▇█")
	glyph := func(known bool, value, ceiling int) rune {
		if !known {
			return '·'
		}
		return blocks[min(len(blocks)-1, max(value, 0)*(len(blocks)-1)/max(ceiling, 1))]
	}
	if !m.jobsFocused && m.devices.cursor < len(m.queue.Cards) {
		card := m.queue.Cards[m.devices.cursor]
		if t := card.Telemetry; t != nil && t.CorePercent != nil {
			load := make([]rune, width)
			for i, sample := range values {
				core, ok := sample.corePercent[card.ID]
				load[i] = glyph(ok, core, 100)
			}
			return []string{
				dashboardTitle.Render(" Last 60s"),
				" AI Core · 0–100%",
				" " + dashboardTitle.Render(string(load)),
			}
		}
	}
	reserved, queued := make([]rune, width), make([]rune, width)
	for i, sample := range values {
		reserved[i] = glyph(!sample.at.IsZero(), sample.reserved, len(m.queue.Cards))
		queued[i] = glyph(!sample.at.IsZero(), sample.queued, waitingMax)
	}
	return []string{
		dashboardTitle.Render(" Last 60s"),
		fmt.Sprintf(" Reserved cards · %d max", len(m.queue.Cards)),
		" " + dashboardTitle.Render(string(reserved)),
		fmt.Sprintf(" Waiting jobs   · %d peak", waitingMax),
		" " + dashboardWarn.Render(string(queued)),
	}
}

func (m dashboard) queueInspector() string {
	lines := []string{dashboardTitle.Render(" Inspector")}
	if job, ok := m.selectedJob(); ok {
		lines = append(lines, jobPreview(job, false)...)
	} else if !m.jobsFocused && m.devices.cursor < len(m.queue.Cards) {
		card := m.queue.Cards[m.devices.cursor]
		lines = append(lines, fmt.Sprintf(" NPU %d   %s %s", card.ID, deviceMark(card.State), printable(card.State)))
		if card.Health != "" {
			lines = append(lines, " Health   "+printable(card.Health))
		}
		if card.BackgroundProcesses > 0 {
			lines = append(lines, fmt.Sprintf(" Allowed processes  %d", card.BackgroundProcesses))
		}
		if card.JobID != 0 {
			lines = append(lines, fmt.Sprintf(" Job      #%d", card.JobID))
		}
		if t := card.Telemetry; t != nil {
			if t.CorePercent != nil {
				lines = append(lines, fmt.Sprintf(" AI Core  %3d%%  %s", *t.CorePercent, miniMeter(float64(*t.CorePercent)/100, 10)))
			}
			if t.HBM != nil && t.HBM.TotalMiB > 0 {
				ratio := float64(t.HBM.UsedMiB) / float64(t.HBM.TotalMiB)
				lines = append(lines, fmt.Sprintf(" HBM      %3.0f%%  %s", 100*ratio, miniMeter(ratio, 10)))
				lines = append(lines, fmt.Sprintf("          %.1f / %.1f GiB", float64(t.HBM.UsedMiB)/1024, float64(t.HBM.TotalMiB)/1024))
			}
			if t.Temperature != nil {
				lines = append(lines, fmt.Sprintf(" Temp     %d°C", *t.Temperature))
			}
		}
	} else {
		lines = append(lines, " Select an NPU or a job.")
	}
	height := m.height - panelRow - 3
	trend := m.activityLines()
	lines = lines[:min(height, len(lines))]
	if len(lines)+len(trend)+1 <= height {
		lines = append(lines, "")
		lines = append(lines, trend...)
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, inspectorWidth, "…")
	}
	return strings.Join(lines, "\n")
}

func miniMeter(ratio float64, width int) string {
	filled := min(max(int(ratio*float64(width)+0.5), 0), width)
	return dashboardTitle.Render(strings.Repeat("━", filled)) + dashboardMuted.Render(strings.Repeat("─", width-filled))
}

func styledJobState(state string) string {
	label := printable(state)
	switch state {
	case api.Running, api.Succeeded:
		return dashboardOK.Render(label)
	case api.Failed, api.Lost:
		return dashboardAlert.Render(label)
	case api.Queued, api.TimedOut:
		return dashboardWarn.Render(label)
	case api.Cancelled:
		return dashboardMuted.Render(label)
	default:
		return label
	}
}

func jobPreview(job api.Job, historical bool) []string {
	lines := []string{
		fmt.Sprintf(" Job #%d", job.ID),
		" " + styledJobState(job.State) + "  ·  " + printable(job.Owner),
	}
	if len(job.Devices) != 0 {
		lines = append(lines, " NPUs     "+deviceIDs(job.Devices))
	} else if len(job.Requested) != 0 {
		lines = append(lines, " Requested  "+deviceIDs(job.Requested))
	}
	if job.FinishedAt != nil {
		lines = append(lines, " Finished "+job.FinishedAt.Local().Format("01-02 15:04:05"))
		if job.StartedAt != nil {
			lines = append(lines, " Runtime  "+compactDuration(job.FinishedAt.Sub(*job.StartedAt)))
		}
	}
	if job.ExitCode != nil {
		lines = append(lines, fmt.Sprintf(" Exit     %d", *job.ExitCode))
	}
	if job.WaitReason != "" {
		for _, line := range strings.Split(ansi.Wrap(printable(job.WaitReason), inspectorWidth-2, ""), "\n") {
			lines = append(lines, " "+line)
		}
	}
	if historical {
		lines = append(lines, "", " ↵ Details     l Logs")
	}
	return lines
}
