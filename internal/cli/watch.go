package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

func newWatch(socket *string) *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:               "watch",
		Short:             "Watch devices and jobs in a live terminal dashboard",
		Long:              "Watch device health, reservations and the shared FIFO queue. Use Tab to switch between devices and jobs, the arrow keys to select rows, r to refresh, and q to exit.",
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
			model := newDashboard(*socket, interval)
			model.fetch = func() (*api.Queue, error) { return fetchQueue(ctx, model.socket) }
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
	response, err := api.Call(ctx, socket, api.Request{Op: "queue", IncludeStats: true})
	if err == nil && response.Queue == nil {
		err = errors.New("scheduler returned no queue data")
	}
	return response.Queue, err
}

type dashboard struct {
	interval      time.Duration
	socket        string
	fetch         func() (*api.Queue, error)
	width, height int
	devices, jobs table.Model
	jobsFocused   bool
	queue         *api.Queue
	updated       time.Time
	fetching      bool
	err           error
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
		m.layout()
	case pollResult:
		m.fetching = false
		m.err = msg.err
		if msg.err == nil {
			m.queue, m.updated = msg.queue, msg.at
			m.syncRows()
		}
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
		case "tab", "shift+tab":
			m.focusJobs(!m.jobsFocused)
		case "left":
			m.focusJobs(false)
		case "right":
			m.focusJobs(true)
		case "r":
			if !m.fetching {
				m.fetching = true
				return m, m.poll
			}
		default:
			var cmd tea.Cmd
			if m.jobsFocused {
				m.jobs, cmd = m.jobs.Update(msg)
			} else {
				m.devices, cmd = m.devices.Update(msg)
			}
			return m, cmd
		}
	}
	return m, nil
}
