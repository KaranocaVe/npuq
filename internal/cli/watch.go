package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

func newWatch(socket *string) *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:               "watch",
		Short:             "Open the live, mouse-enabled NPU dashboard",
		Long:              "Watch the live device pool and queue, browse finished jobs, and chart outcomes. The live screen shows recent results. Click Full history or Card stats to drill in, or use 1, 2, and 3 for Live, History, and Usage. History supports result and owner filters, job ID lookup, details, and logs. Press ? for view-specific shortcuts and 0 to clear History filters. In Usage, press b for per-card job counts and runtime, and u to switch which metric the bars show. Job owners and root can read logs or cancel jobs.",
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
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			model := newDashboard(*socket, interval)
			model.ctx = ctx
			model.uid = uint32(os.Geteuid())
			model.inbox = make(chan queueUpdate, 1)
			go readQueue(ctx, model.socket, interval, model.inbox)
			program := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithoutSignalHandler())
			_, err := program.Run()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "poll interval when connected to an older scheduler")
	return cmd
}

func fetchQueue(ctx context.Context, socket string) (*api.Queue, error) {
	response, err := dashboardCall(ctx, socket, api.Request{Op: "queue", IncludeStats: true})
	if err == nil && response.Queue == nil {
		err = errors.New("scheduler returned no queue data")
	}
	return response.Queue, err
}

func dashboardCall(ctx context.Context, socket string, req api.Request) (api.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return api.Call(ctx, socket, req)
}

type queueUpdate struct {
	queue  *api.Queue
	at     time.Time
	err    error
	stream bool
}

func readQueue(ctx context.Context, socket string, interval time.Duration, inbox chan queueUpdate) {
	defer close(inbox)
	publish := func(update queueUpdate) {
		select {
		case <-inbox: // Only the newest snapshot is needed if rendering is behind.
		default:
		}
		inbox <- update
	}
	for ctx.Err() == nil {
		err := api.Watch(ctx, socket, func(q *api.Queue) {
			publish(queueUpdate{queue: q, at: time.Now(), stream: true})
		})
		if errors.Is(err, api.ErrWatchUnsupported) {
			for ctx.Err() == nil {
				q, err := fetchQueue(ctx, socket)
				publish(queueUpdate{queue: q, at: time.Now(), err: err})
				if err != nil || !after(ctx, interval) {
					break
				}
			}
		} else if ctx.Err() == nil {
			publish(queueUpdate{err: err})
		}
		if !after(ctx, time.Second) {
			return
		}
	}
}

func after(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type dashboard struct {
	ctx           context.Context
	uid           uint32
	interval      time.Duration
	socket        string
	inbox         chan queueUpdate
	width, height int
	live          liveLayout
	devices, jobs dashboardGrid
	jobsFocused   bool
	queue         *api.Queue
	updated, now  time.Time
	stream        bool
	err           error
	status        string
	refreshing    bool
	actionPending bool
	confirm       int64
	logJob        int64
	logs          viewport.Model
	logPending    bool
	logFollow     bool
	logRequest    uint64
	archive       archiveView
	helpOpen      bool
	activity      []activitySample
	recent        recentHistory
}

type clockTick time.Time
type manualUpdate queueUpdate
type actionResult struct {
	op      string
	id      int64
	request uint64
	res     api.Response
	err     error
}

func (m dashboard) listen() tea.Msg {
	select {
	case <-m.ctx.Done():
		return nil
	case update, ok := <-m.inbox:
		if !ok {
			return nil
		}
		return update
	}
}

func nextClock() tea.Cmd {
	return tea.Tick(time.Second, func(now time.Time) tea.Msg { return clockTick(now) })
}

func (m dashboard) Init() tea.Cmd { return tea.Batch(m.listen, nextClock()) }

func (m *dashboard) applyUpdate(update queueUpdate) {
	m.err = update.err
	if update.queue != nil {
		m.queue, m.updated = update.queue, update.at
		m.now = maxTime(m.now, update.at)
		m.syncRows()
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}

func (m dashboard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
	case queueUpdate:
		m.stream = msg.stream
		m.applyUpdate(msg)
		return m, m.listen
	case manualUpdate:
		m.refreshing = false
		if msg.at.After(m.updated) {
			m.applyUpdate(queueUpdate(msg))
		}
	case clockTick:
		m.now = maxTime(m.now, time.Time(msg))
		m.recordActivity()
		if m.queue != nil {
			m.syncRows()
		}
		var refresh tea.Cmd
		if m.logJob != 0 && m.logFollow && !m.logPending {
			refresh = m.refreshLogs()
		} else if m.shouldRefreshArchive() {
			refresh = m.loadArchive(false)
		} else if m.shouldRefreshRecent() {
			refresh = m.loadRecent()
		}
		return m, tea.Batch(nextClock(), refresh)
	case actionResult:
		m.actionResult(msg)
	case archiveResult:
		m.applyArchive(msg)
	case recentResult:
		m.recent.pending, m.recent.failed = false, msg.err != nil
		if msg.err == nil {
			m.recent.jobs = msg.jobs
			m.recent.loaded = true
		}
	case detailResult:
		m.applyDetail(msg)
	case tea.PasteMsg:
		if m.archive.finding {
			var cmd tea.Cmd
			m.archive.find, cmd = m.archive.find.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case tea.MouseClickMsg:
		return m.handleClick(msg)
	case tea.MouseWheelMsg:
		m.handleWheel(msg)
	}
	return m, nil
}
