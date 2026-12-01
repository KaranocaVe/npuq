//go:build linux

package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/KaranocaVe/npuq/internal/device"
	"github.com/KaranocaVe/npuq/internal/runner"
	"golang.org/x/sys/unix"
)

type Options struct {
	Socket, StateDir, Group, Devices, Exclude, NPUSMI string
	Background                                        []string
	PollInterval                                      time.Duration
}

type daemon struct {
	mu           sync.Mutex
	store        *store
	ids          []int
	eligible     []int
	probe        map[int]device.State
	jobRoot      string
	watchSlots   chan struct{}
	queueUpdated chan struct{}
	lastQueue    api.Response
}

func monitor(ctx context.Context, executable string) (*device.Monitor, error) {
	if executable == "" {
		for _, path := range []string{"/usr/local/Ascend/driver/tools/npu-smi", "/usr/local/bin/npu-smi", "/usr/bin/npu-smi"} {
			if unix.Access(path, unix.X_OK) == nil {
				executable = path
				break
			}
		}
	}
	if !filepath.IsAbs(executable) {
		return nil, errors.New("set --npu-smi to the absolute path of the driver tool")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return device.Open(ctx, executable)
}

func Doctor(ctx context.Context, socket, executable string, out io.Writer) error {
	m, err := monitor(ctx, executable)
	if err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	status, err := m.Probe(probeCtx)
	if err != nil {
		return err
	}
	unknown := false
	for _, id := range m.IDs() {
		state := status[id]
		if !state.Known {
			unknown = true
			fmt.Fprintf(out, "device %d: unknown\n", id)
			continue
		}
		fmt.Fprintf(out, "device %d: health=%s occupied=%t\n", id, state.Health, state.Busy)
	}
	report, err := api.Call(ctx, socket, api.Request{Op: "queue"})
	if err == nil && report.Queue != nil {
		fmt.Fprintf(out, "scheduler: %s (%d jobs)\n", socket, len(report.Queue.Jobs))
	} else if err == nil {
		fmt.Fprintln(out, "scheduler: unexpected response")
	} else {
		fmt.Fprintf(out, "scheduler: %v\n", err)
	}
	if unknown {
		return errors.New("could not verify all device states")
	}
	return nil
}

func secureDir(path string, mode os.FileMode, forbidden os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&forbidden != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("%s must be a directory owned by the service user with permissions no broader than %04o", path, 0777&^forbidden)
	}
	return nil
}

func runLock(stateDir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(stateDir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("lock state directory: %w", err)
	}
	return file, nil
}

func listen(opts Options) (*net.UnixListener, error) {
	if err := secureDir(filepath.Dir(opts.Socket), 0755, 0022); err != nil {
		return nil, err
	}
	gid := -1
	if opts.Group != "" {
		group, err := user.LookupGroup(opts.Group)
		if err != nil {
			return nil, fmt.Errorf("socket group %q: %w", opts.Group, err)
		}
		gid, err = strconv.Atoi(group.Gid)
		if err != nil {
			return nil, err
		}
	}
	// Only remove sockets that are positively identified as stale.
	if info, err := os.Lstat(opts.Socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, fmt.Errorf("refusing to replace %s", opts.Socket)
		}
		conn, err := net.DialTimeout("unix", opts.Socket, time.Second)
		if err == nil {
			conn.Close()
			return nil, fmt.Errorf("scheduler already listening at %s", opts.Socket)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("inspect socket: %w", err)
		}
		if err := os.Remove(opts.Socket); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	mask := unix.Umask(0077)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: opts.Socket, Net: "unix"})
	unix.Umask(mask)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(opts.Socket, 0600); err != nil {
		l.Close()
		return nil, err
	}
	if gid >= 0 {
		if err := os.Chown(opts.Socket, -1, gid); err != nil {
			l.Close()
			return nil, err
		}
		if err := os.Chmod(opts.Socket, 0660); err != nil {
			l.Close()
			return nil, err
		}
	}
	return l, nil
}

func Serve(ctx context.Context, opts Options) error {
	if !filepath.IsAbs(opts.Socket) || !filepath.IsAbs(opts.StateDir) || opts.PollInterval <= 0 {
		return errors.New("absolute socket and state paths and a positive poll interval are required")
	}
	if err := secureDir(opts.StateDir, 0700, 0077); err != nil {
		return err
	}
	lock, err := runLock(opts.StateDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	jobRoot := filepath.Join(opts.StateDir, "jobs")
	if err := secureDir(jobRoot, 0700, 0077); err != nil {
		return err
	}
	m, err := monitor(ctx, opts.NPUSMI)
	if err != nil {
		return err
	}
	ids := m.IDs()
	eligible := slices.Clone(ids)
	if opts.Devices != "" && opts.Devices != "auto" {
		eligible, err = listIDs(opts.Devices)
		if err != nil {
			return err
		}
	}
	exclude, err := listIDs(opts.Exclude)
	if err != nil {
		return err
	}
	for _, id := range append(slices.Clone(eligible), exclude...) {
		if !slices.Contains(ids, id) {
			return fmt.Errorf("logical device %d not found by npu-smi", id)
		}
	}
	eligible = slices.DeleteFunc(eligible, func(id int) bool { return slices.Contains(exclude, id) })
	if len(eligible) == 0 {
		return errors.New("the configured pool contains no available device IDs")
	}
	for _, entry := range opts.Background {
		id, process, err := parseBackground(entry)
		if err != nil {
			return err
		}
		if !slices.Contains(eligible, id) {
			return fmt.Errorf("background process device %d is outside the scheduling pool", id)
		}
		if err := m.AllowBackground(id, process.matches); err != nil {
			return err
		}
	}
	store, err := openStore(opts.StateDir)
	if err != nil {
		return err
	}
	defer store.Close()
	l, err := listen(opts)
	if err != nil {
		return err
	}
	defer l.Close()
	log.Printf("npuq listening on %s; scheduled logical devices %v", opts.Socket, eligible)
	d := &daemon{
		store: store, ids: ids, eligible: eligible, jobRoot: jobRoot,
		watchSlots: make(chan struct{}, 16),
	}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	wg.Go(func() {
		<-runCtx.Done()
		_ = l.Close()
	})
	wg.Go(func() {
		ticker := time.NewTicker(opts.PollInterval)
		defer ticker.Stop()
		for runCtx.Err() == nil {
			probeCtx, cancel := context.WithTimeout(runCtx, 8*time.Second)
			probe, err := m.Probe(probeCtx)
			cancel()
			if runCtx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("device probe: %v", err)
				probe = nil
			}
			d.mu.Lock()
			d.probe = probe
			err = d.tick()
			d.refreshQueue(false)
			d.mu.Unlock()
			if err != nil {
				log.Printf("schedule: %v", err)
			}
			select {
			case <-runCtx.Done():
			case <-ticker.C:
			}
		}
	})
	wg.Go(func() { d.queueHeartbeat(runCtx) })
	slots := make(chan struct{}, 64)
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if runCtx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			wg.Go(func() {
				defer func() { <-slots }()
				d.handle(runCtx, conn)
			})
		default:
			_ = conn.Close()
		}
	}
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}

func (d *daemon) handle(ctx context.Context, conn *net.UnixConn) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	uid, err := peerUID(conn)
	if err != nil {
		return
	}
	var req api.Request
	if err := json.NewDecoder(io.LimitReader(conn, 256<<10)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(api.Response{Error: "invalid or oversized request"})
		return
	}
	if req.Op == "watch" {
		d.serveWatch(ctx, conn, req.IncludeStats)
		return
	}
	var response api.Response
	if req.Op == "history" || req.Op == "trend" || req.Op == "card-stats" {
		queryCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		switch req.Op {
		case "history":
			response.History, err = d.store.history(queryCtx, uid, req.History)
		case "trend":
			response.Trend, err = d.store.outcomeTrend(queryCtx, uid, req.Trend, time.Now())
		case "card-stats":
			response.CardStats, err = d.store.cardStats(queryCtx, uid, req.CardStats, time.Now())
		}
	} else {
		d.mu.Lock()
		response, err = d.dispatch(uid, req)
		if err == nil && (req.Op == "submit" || req.Op == "cancel") {
			d.refreshQueue(false)
		}
		d.mu.Unlock()
	}
	if err != nil {
		response = api.Response{Error: err.Error()}
	}
	_ = json.NewEncoder(conn).Encode(response)
}

func (d *daemon) dispatch(uid uint32, req api.Request) (api.Response, error) {
	switch req.Op {
	case "submit":
		if err := validate(req.Submit, d.eligible); err != nil {
			return api.Response{}, err
		}
		owner, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
		if err != nil {
			return api.Response{}, fmt.Errorf("resolve submitting account: %w", err)
		}
		r, err := d.store.insert(uid, owner.Username, *req.Submit)
		return api.Response{Job: &r.Job}, err
	case "queue":
		q, err := d.queue(req.IncludeStats)
		return api.Response{Queue: &q}, err
	case "status", "cancel", "logs":
		if req.JobID <= 0 {
			return api.Response{}, errors.New("a positive job ID is required")
		}
	default:
		return api.Response{}, errors.New("unknown operation")
	}
	r, err := d.store.get(req.JobID)
	if errors.Is(err, sql.ErrNoRows) {
		return api.Response{}, errors.New("job not found")
	}
	if err != nil {
		return api.Response{}, err
	}
	if uid != 0 && r.UID != uid {
		if req.Op == "status" {
			r.Spec, r.Message = nil, ""
			return api.Response{Job: &r.Job}, nil
		}
		return api.Response{}, errors.New("only the job owner or root can perform this operation")
	}
	switch req.Op {
	case "logs":
		if req.Tail < 1 || req.Tail > 10000 {
			return api.Response{}, errors.New("--tail must be between 1 and 10000")
		}
		if r.Dir == "" {
			return api.Response{}, nil
		}
		data, truncated, err := tailLog(runner.LogPath(r.Dir), req.Tail)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return api.Response{Log: data, Truncated: truncated}, err
	case "cancel":
		if r.State == api.Queued {
			now := time.Now().UTC()
			r.State, r.FinishedAt, r.Message = api.Cancelled, &now, "cancelled before launch"
			err = d.store.save(r)
		} else if !api.Terminal(r.State) {
			r.CancelRequested = true
			r.Message = "cancellation requested"
			if err = d.store.save(r); err == nil {
				err = runner.Cancel(r.Dir)
			}
		}
		return api.Response{Job: &r.Job}, err
	default:
		return api.Response{Job: &r.Job}, nil
	}
}

func (d *daemon) cardStatus() ([]api.Card, error) {
	held, err := d.store.reservations()
	if err != nil {
		return nil, err
	}
	cards := make([]api.Card, 0, len(d.ids))
	for _, id := range d.ids {
		status := d.probe[id]
		card := api.Card{ID: id, Health: status.Health, JobID: held[id], BackgroundProcesses: status.BackgroundProcesses, Telemetry: status.Telemetry}
		switch {
		case card.JobID != 0:
			card.State = "reserved"
		case !slices.Contains(d.eligible, id):
			card.State = "excluded"
		case !status.Known:
			card.State = "unknown"
		case !strings.EqualFold(status.Health, "OK"):
			card.State = "unhealthy"
		case status.Busy:
			card.State = "external"
		default:
			card.State = "free"
		}
		cards = append(cards, card)
	}
	return cards, nil
}

func (d *daemon) queue(includeStats bool) (api.Queue, error) {
	cards, err := d.cardStatus()
	if err != nil {
		return api.Queue{}, err
	}
	items, err := d.store.queue()
	if err != nil {
		return api.Queue{}, err
	}
	q := api.Queue{Jobs: make([]api.Job, 0, len(items)), Cards: cards}
	headSeen := false
	for _, r := range items {
		job := r.Job
		job.Spec, job.Message = nil, ""
		if job.State == api.Queued {
			if headSeen {
				job.WaitReason = "waiting behind earlier jobs"
			} else {
				_, job.WaitReason = choose(job, cards)
				if job.WaitReason == "" {
					job.WaitReason = "awaiting dispatch"
				}
				headSeen = true
			}
		}
		q.Jobs = append(q.Jobs, job)
	}
	if includeStats {
		q.Stats, err = d.store.queueStats(time.Now())
	}
	return q, err
}

func (d *daemon) tick() error {
	held, err := d.store.held()
	if err != nil {
		return err
	}
	for _, r := range held {
		if err := d.reconcile(r); err != nil {
			return err
		}
	}
	for {
		r, err := d.store.head()
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		cards, err := d.cardStatus()
		if err != nil {
			return err
		}
		devices, _ := choose(r.Job, cards)
		if len(devices) == 0 {
			return nil
		}
		if err := d.launch(r, devices); err != nil {
			return err
		}
	}
}

func (d *daemon) launch(r record, devices []int) error {
	r.Devices = devices
	r.Dir = filepath.Join(d.jobRoot, fmt.Sprintf("%d-%s", r.ID, rand.Text()))
	r.State = api.Starting
	if err := d.store.reserve(r); err != nil {
		return err
	}
	spec := r.Spec
	launch, err := runner.New(r.Dir, runner.Spec{
		UID: r.UID, Dir: spec.Dir, Argv: spec.Argv, EnvScript: spec.EnvScript,
		NoEnv: spec.NoEnv, Mode: spec.Mode, Devices: devices, TimeLimit: spec.TimeLimit,
	})
	if err != nil {
		now := time.Now().UTC()
		r.State, r.FinishedAt, r.Message = api.Failed, &now, err.Error()
		return d.store.finish(r, true)
	}
	defer launch.Abort()
	r.Process = identity(launch.Identity)
	if err := d.store.save(r); err != nil {
		return err
	}
	if err := launch.Release(); err != nil {
		return fmt.Errorf("release job %d: %w", r.ID, err)
	}
	now := time.Now().UTC()
	r.State, r.StartedAt = api.Running, &now
	return d.store.save(r)
}

func (d *daemon) reconcile(r record) error {
	if r.Process.PID == 0 {
		now := time.Now().UTC()
		r.State, r.FinishedAt, r.Message = api.Lost, &now, "scheduler stopped before job launch"
		return d.store.finish(r, true)
	}
	id := runner.Identity(r.Process)
	result, err := runner.ReadResult(r.Dir)
	if err != nil && runner.Alive(id) {
		if r.CancelRequested {
			return runner.Cancel(r.Dir)
		}
		return nil
	}
	if err != nil {
		result, err = runner.ReadResult(r.Dir)
	}
	if !api.Terminal(r.State) {
		now := time.Now().UTC()
		r.FinishedAt = &now
		if err == nil {
			r.State, r.ExitCode, r.Message = result.State, &result.ExitCode, result.Message
		} else {
			r.State, r.Message = api.Lost, "supervisor stopped without a result"
		}
	}
	// Wait for a device sample taken after the supervisor or orphan group stopped.
	if !r.Quiescent {
		r.Quiescent = err == nil
		if !r.Quiescent {
			r.Quiescent, err = runner.Quiescent(r.Dir, id)
			if err != nil {
				log.Printf("job %d process group cannot be verified: %v", r.ID, err)
			}
		}
		return d.store.save(r)
	}
	release := true
	for _, id := range r.Devices {
		state := d.probe[id]
		release = release && state.Known && !state.Busy
	}
	return d.store.finish(r, release)
}
