package cli

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The same pane bounds drive rendering, table viewports, and mouse input.
type livePane struct {
	x, y, width, height int
}

func (p livePane) bodyWidth() int   { return max(0, p.width-2) }
func (p livePane) bodyHeight() int  { return max(0, p.height-2) }
func (p livePane) hasSummary() bool { return p.height >= 6 }
func (p livePane) tableRow() int    { return p.y + 2 }

func (p livePane) contains(x, y int) bool {
	return x > p.x && x < p.x+p.width-1 && y >= p.y && y < p.y+p.height-1
}

func (p livePane) buttonX(button dashboardButton) int {
	return p.x + p.width - buttonWidth(button) - 2
}

type liveLayout struct {
	devices, jobs, recent      livePane
	selection, activity, usage livePane
}

func layoutLive(width, height int) liveLayout {
	if width < minWidth || height < minHeight {
		return liveLayout{}
	}
	// Leave one row above the panes for connection status and two below for actions.
	body := height - 3
	if width < 80 {
		recent := min(recentLimit+2, 3+(body-11)/4)
		devices := min(12, (body-recent+1)/2)
		jobs := body - devices - recent
		return liveLayout{
			devices: livePane{0, 1, width, devices},
			jobs:    livePane{0, 1 + devices, width, jobs},
			recent:  livePane{0, 1 + devices + jobs, width, recent},
		}
	}

	left := min(52, 44+(width-80)/16)
	devices := body
	if body >= 16 {
		devices = 12
	}
	layout := liveLayout{
		devices: livePane{0, 1, left, devices},
	}
	if devices < body {
		layout.selection = livePane{0, 1 + devices, left, body - devices}
	}
	centerX, centerWidth := left+1, width-left-1
	switch {
	case width >= 112 && body >= 18:
		right := min(43, 31+(width-112)/8)
		centerWidth -= right + 1
		rightX := width - right
		activity := body - min(10, body/2)
		layout.activity = livePane{rightX, 1, right, activity}
		layout.usage = livePane{rightX, 1 + activity, right, body - activity}
	case body >= 20:
		layout.usage = livePane{centerX, 1 + body - 5, centerWidth, 5}
		body -= layout.usage.height
	}
	recent := min(recentLimit+2, max(4, body*2/5))
	layout.jobs = livePane{centerX, 1, centerWidth, body - recent}
	layout.recent = livePane{centerX, 1 + layout.jobs.height, centerWidth, recent}
	return layout
}

func (p livePane) draw(canvas []string, title string, focused bool, button *dashboardButton, body []string) {
	if p.height == 0 {
		return
	}
	frame := dashboardMuted
	if focused {
		frame = dashboardTitle
		title = "▸ " + title
	}
	inner := p.bodyWidth()
	control := ""
	if button != nil {
		control = renderButtons([]dashboardButton{*button}) + frame.Render("─")
	}
	title = " " + title + " "
	start := ansi.Truncate(title, inner-1-ansi.StringWidth(control), "…")
	rule := strings.Repeat("─", inner-1-ansi.StringWidth(start)-ansi.StringWidth(control))
	p.place(canvas, 0, frame.Render("╭─")+dashboardTitle.Render(start)+frame.Render(rule)+control+frame.Render("╮"))
	for i := range p.bodyHeight() {
		line := ""
		if i < len(body) {
			line = ansi.Truncate(body[i], inner, "…")
		}
		p.place(canvas, i+1, frame.Render("│")+line+strings.Repeat(" ", inner-ansi.StringWidth(line))+frame.Render("│"))
	}
	p.place(canvas, p.height-1, frame.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

func (p livePane) place(canvas []string, row int, line string) {
	prior := canvas[p.y-1+row]
	canvas[p.y-1+row] = prior + strings.Repeat(" ", p.x-ansi.StringWidth(prior)) + line
}
