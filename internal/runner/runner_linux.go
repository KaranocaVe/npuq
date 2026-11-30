package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

const (
	specFile   = "spec.json"
	groupFile  = "group.json"
	resultFile = "result.json"
	cancelFile = "cancel"
	gateSignal = "1\n"
)

type Spec struct {
	UID       uint32
	Dir       string
	Argv      []string
	EnvScript string
	NoEnv     bool
	Mode      string
	Devices   []int
	TimeLimit time.Duration
}

type Identity struct {
	BootID    string `json:"boot_id"`
	PID       int    `json:"pid"`
	StartTime uint64 `json:"start_time"`
}

type Result struct {
	State    string `json:"state"`
	ExitCode int    `json:"exit_code"`
	Message  string `json:"message,omitempty"`
}

// Launch holds the gate that keeps the supervisor from starting the job.
type Launch struct {
	Identity Identity
	mu       sync.Mutex
	gate     *os.File
}

// New starts the supervisor in its own session. The caller must persist its
// identity before releasing the gate.
func New(dir string, spec Spec) (*Launch, error) {
	if err := validateSpec(spec); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := writeJSON(dir, specFile, spec); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(LogPath(dir), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	cmd := exec.Command(path, "__supervise", dir)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.ExtraFiles = []*os.File{reader}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("start supervisor: %w", err)
	}
	id, err := processIdentity(cmd.Process.Pid)
	if err != nil {
		_ = writer.Close()
		_ = cmd.Wait()
		return nil, fmt.Errorf("identify supervisor: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	ready = true
	return &Launch{Identity: id, gate: writer}, nil
}

func (l *Launch) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gate == nil {
		return errors.New("launch gate is closed")
	}
	err := openGate(l.gate)
	l.gate = nil
	return err
}

func (l *Launch) Abort() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gate != nil {
		_ = l.gate.Close()
		l.gate = nil
	}
}

func openGate(gate *os.File) error {
	_, err := io.WriteString(gate, gateSignal)
	_ = gate.Close()
	return err
}

func LogPath(dir string) string { return filepath.Join(dir, "job.log") }

func ReadResult(dir string) (Result, error) {
	var result Result
	if err := readJSON(dir, resultFile, &result); err != nil {
		return Result{}, err
	}
	switch result.State {
	case api.Succeeded, api.Failed, api.Cancelled, api.TimedOut:
		return result, nil
	default:
		return Result{}, fmt.Errorf("invalid supervisor result state %q", result.State)
	}
}

func Cancel(dir string) error {
	file, err := os.OpenFile(filepath.Join(dir, cancelFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return syncDir(dir)
}

func cancelled(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, cancelFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func validateSpec(spec Spec) error {
	if !filepath.IsAbs(spec.Dir) || len(spec.Argv) == 0 || spec.Argv[0] == "" || spec.TimeLimit <= 0 {
		return errors.New("job requires an absolute working directory, a command and a positive time limit")
	}
	switch spec.Mode {
	case "", "masked", "explicit":
		return nil
	default:
		return fmt.Errorf("invalid device mode %q", spec.Mode)
	}
}

func readJSON(dir, name string, value any) error {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func writeJSON(dir, name string, value any) error {
	file, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(value)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
