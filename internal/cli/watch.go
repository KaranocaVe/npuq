package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

func newWatch(socket *string) *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:               "watch",
		Short:             "Watch devices and jobs in a live terminal dashboard",
		Long:              "Watch device health, reservations and the shared FIFO queue. Use the arrow keys to scroll, r to refresh, and q to exit.",
		Example:           "  npuq watch\n  npuq watch --interval 5s",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if interval < 250*time.Millisecond {
				return errors.New("--interval must be at least 250ms")
			}
			in, inOK := cmd.InOrStdin().(*os.File)
			out, outOK := cmd.OutOrStdout().(*os.File)
			if !inOK || !outOK || !term.IsTerminal(in.Fd()) || !term.IsTerminal(out.Fd()) {
				return errors.New("watch requires a terminal; use npuq queue --json for scripts")
			}
			ctx := cmd.Context()
			model := dashboard{
				interval: interval,
				socket:   *socket,
				fetching: true,
				fetch:    func() (*api.Queue, error) { return fetchQueue(ctx, *socket) },
			}
			program := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithoutSignalHandler())
			_, err := program.Run()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "time between polls")
	return cmd
}

func fetchQueue(ctx context.Context, socket string) (*api.Queue, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	response, err := api.Call(ctx, socket, api.Request{Op: "queue"})
	if err == nil && response.Queue == nil {
		err = errors.New("scheduler returned no queue data")
	}
	return response.Queue, err
}

type dashboard struct {
	interval              time.Duration
	socket                string
	fetch                 func() (*api.Queue, error)
	width, height, offset int
	queue                 *api.Queue
	updated               time.Time
	fetching              bool
	err                   error
}

type pollTick struct{}
type pollResult struct {
	queue *api.Queue
	at    time.Time
	err   error
}

func (m dashboard) poll() tea.Msg {
	queue, err := m.fetch()
	return pollResult{queue: queue, at: time.Now(), err: err}
}

func (m dashboard) nextTick() tea.Cmd {
	return tea.Tick(m.interval, func(time.Time) tea.Msg { return pollTick{} })
}

func (m dashboard) Init() tea.Cmd { return tea.Batch(m.poll, m.nextTick()) }

func (m dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case pollResult:
		m.fetching = false
		m.err = msg.err
		if msg.err == nil {
			m.queue, m.updated = msg.queue, msg.at
		}
		m.offset = min(m.offset, m.maxOffset(len(m.lines())))
		return m, nil
	case pollTick:
		if !m.fetching {
			m.fetching = true
			return m, tea.Batch(m.poll, m.nextTick())
		}
		return m, m.nextTick()
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "r":
			if !m.fetching {
				m.fetching = true
				return m, m.poll
			}
		case "down", "j":
			m.offset++
		case "up", "k":
			m.offset--
		case "pgdown":
			m.offset += m.pageSize()
		case "pgup":
			m.offset -= m.pageSize()
		case "home":
			m.offset = 0
		case "end":
			m.offset = m.maxOffset(len(m.lines()))
		}
	}
	m.offset = min(max(m.offset, 0), m.maxOffset(len(m.lines())))
	return m, nil
}

func (m dashboard) pageSize() int { return max(m.height-4, 1) }

func (m dashboard) maxOffset(lines int) int { return max(lines-m.pageSize(), 0) }

func (m dashboard) View() tea.View {
	if m.height == 0 || m.width == 0 {
		return tea.View{AltScreen: true}
	}
	lines := m.lines()
	offset := min(m.offset, m.maxOffset(len(lines)))
	end := min(offset+m.pageSize(), len(lines))
	status := "Connecting to " + m.socket
	if m.err != nil {
		status = "Disconnected · retrying · " + m.err.Error()
	} else if !m.updated.IsZero() {
		status = fmt.Sprintf("Updated %s  ·  Refresh %s", m.updated.Format("15:04:05"), m.interval)
	}
	footer := "↑↓ scroll  ·  r refresh  ·  q quit"
	if end-offset < len(lines) {
		footer += fmt.Sprintf("  ·  %d–%d/%d", offset+1, end, len(lines))
	}
	output := []string{"npuq   Ascend NPU queue", status, ""}
	output = append(output, lines[offset:end]...)
	output = append(output, footer)
	if m.height < 5 {
		output = []string{"npuq", status, "q quit"}
	}
	output = output[:min(m.height, len(output))]
	for i, line := range output {
		output[i] = ansi.Truncate(printable(line), m.width, "…")
	}
	view := tea.NewView(strings.Join(output, "\n"))
	view.AltScreen = true
	return view
}

func (m dashboard) lines() []string {
	if m.queue == nil {
		return nil
	}
	cards := m.queue.Cards
	lines := []string{fmt.Sprintf("DEVICES (%d)", len(cards)), "ID   STATE       HEALTH   JOB"}
	for _, card := range cards {
		job := "–"
		if card.JobID > 0 {
			job = "#" + strconv.FormatInt(card.JobID, 10)
		}
		lines = append(lines, fmt.Sprintf("%-4d %-11s %-8s %s", card.ID, card.State, card.Health, job))
	}
	lines = append(lines, "", fmt.Sprintf("QUEUE (%d active)", len(m.queue.Jobs)))
	if len(m.queue.Jobs) == 0 {
		return append(lines, "No active jobs.")
	}
	lines = append(lines, "ID       OWNER        STATE       DEVICES    WAIT REASON")
	for _, job := range m.queue.Jobs {
		devices := "-"
		switch {
		case len(job.Devices) > 0:
			devices = deviceIDs(job.Devices)
		case len(job.Requested) > 0:
			devices = deviceIDs(job.Requested)
		case job.Cards > 0:
			devices = fmt.Sprintf("%d needed", job.Cards)
		}
		lines = append(lines, fmt.Sprintf("%-8d %-12s %-11s %-10s %s", job.ID, job.Owner, job.State, devices, job.WaitReason))
	}
	return lines
}

func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
}
