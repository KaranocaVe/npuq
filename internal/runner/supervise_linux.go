package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"golang.org/x/sys/unix"
)

const (
	pollInterval = 100 * time.Millisecond
	termGrace    = 2 * time.Second
)

const jobScript = `
IFS= read -r gate <&3 || exit 125
exec 3<&-
[[ $gate == 1 ]] || exit 125
readonly npuq_dir=$1 npuq_env=$2 npuq_mode=$3 npuq_devices=$4
shift 4
readonly -a npuq_argv=("$@")
builtin cd -- "$npuq_dir" || exit 125
if [[ -n $npuq_env ]]; then
    builtin source -- "$npuq_env"
    npuq_source_status=$?
    (( npuq_source_status == 0 )) || exit "$npuq_source_status"
    builtin cd -- "$npuq_dir" || exit 125
fi
builtin unset -v ASCEND_DEVICE_ID || exit 125
builtin export NPUQ_DEVICE_IDS="$npuq_devices" || exit 125
if [[ $npuq_mode == explicit ]]; then
    builtin unset -v ASCEND_RT_VISIBLE_DEVICES || exit 125
else
    builtin export ASCEND_RT_VISIBLE_DEVICES="$npuq_devices" || exit 125
fi
builtin exec -- "${npuq_argv[@]}"
`

// Supervise is the __supervise entry point. The daemon gives each invocation a
// private directory and an inherited launch gate at fd 3.
func Supervise(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("supervisor requires an owner-only job directory")
	}
	gate := os.NewFile(3, "launch gate")
	var signal [len(gateSignal)]byte
	_, err = io.ReadFull(gate, signal[:])
	_ = gate.Close()
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read launch gate: %w", err)
	}
	if string(signal[:]) != gateSignal {
		return errors.New("invalid launch signal")
	}
	var spec Spec
	if err := readJSON(dir, specFile, &spec); err != nil {
		return writeStartFailure(dir, err)
	}
	if err := validateSpec(spec); err != nil {
		return writeStartFailure(dir, err)
	}
	stop, err := cancelled(dir)
	if err != nil {
		return writeStartFailure(dir, err)
	}
	if stop {
		return writeJSON(dir, resultFile, Result{
			State: api.Cancelled, ExitCode: 128 + int(unix.SIGTERM), Message: "cancelled before command started",
		})
	}
	// Adopt orphaned grandchildren so they can be reaped even if the
	// submitted command exits while they are still running.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return writeStartFailure(dir, fmt.Errorf("become child subreaper: %w", err))
	}
	cmd, group, started, err := startCommand(dir, spec)
	if err != nil {
		return writeStartFailure(dir, err)
	}
	result, err := monitor(dir, cmd, group, started.Add(spec.TimeLimit))
	if err != nil {
		return err
	}
	return writeJSON(dir, resultFile, result)
}

func writeStartFailure(dir string, err error) error {
	_, _ = fmt.Fprintln(os.Stderr, err)
	return writeJSON(dir, resultFile, Result{State: api.Failed, ExitCode: 125, Message: err.Error()})
}

func startCommand(dir string, spec Spec) (*exec.Cmd, Identity, time.Time, error) {
	empty := Identity{}
	account, err := user.LookupId(strconv.FormatUint(uint64(spec.UID), 10))
	if err != nil {
		return nil, empty, time.Time{}, fmt.Errorf("look up job UID %d: %w", spec.UID, err)
	}
	cred, err := credentials(spec.UID, account)
	if err != nil {
		return nil, empty, time.Time{}, err
	}
	envScript := spec.EnvScript
	switch {
	case spec.NoEnv:
		envScript = ""
	case envScript == "":
		envScript = filepath.Join(account.HomeDir, "Ascend", "cann", "set_env.sh")
	case !filepath.IsAbs(envScript):
		envScript = "./" + envScript
	}
	devices := slices.Clone(spec.Devices)
	slices.Sort(devices)
	ids := make([]string, len(devices))
	for i, device := range devices {
		ids[i] = strconv.Itoa(device)
	}
	args := []string{"--noprofile", "--norc", "-c", jobScript, "npuq", spec.Dir, envScript, spec.Mode, strings.Join(ids, ",")}
	cmd := exec.Command("/bin/bash", append(args, spec.Argv...)...)
	// Go changes cmd.Dir before dropping credentials. Open the job cwd in
	// the Bash process instead, after the kernel has installed the job UID.
	cmd.Dir = "/"
	cmd.Env = []string{
		"HOME=" + account.HomeDir,
		"USER=" + account.Username,
		"LOGNAME=" + account.Username,
		"SHELL=/bin/bash",
		"PATH=/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin:" + filepath.Join(account.HomeDir, ".local", "bin"),
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, empty, time.Time{}, err
	}
	defer reader.Close()
	cmd.ExtraFiles = []*os.File{reader}
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		return nil, empty, time.Time{}, fmt.Errorf("start job shell: %w", err)
	}
	group, err := processIdentity(cmd.Process.Pid)
	if err == nil {
		// A dead supervisor with a missing record never opened this gate.
		err = writeJSON(dir, groupFile, group)
	}
	if err != nil {
		_ = writer.Close()
		_ = cmd.Wait()
		return nil, empty, time.Time{}, fmt.Errorf("record job process group: %w", err)
	}
	started := time.Now()
	if err := openGate(writer); err != nil {
		_ = cmd.Wait()
		return nil, empty, time.Time{}, fmt.Errorf("release job shell: %w", err)
	}
	return cmd, group, started, nil
}

func credentials(uid uint32, account *user.User) (*syscall.Credential, error) {
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("parse job GID: %w", err)
	}
	if os.Geteuid() != 0 {
		if uint32(os.Geteuid()) != uid || uint64(os.Getegid()) != gid {
			return nil, errors.New("changing job UID or GID requires root")
		}
		return nil, nil
	}
	ids, err := account.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("look up groups for job UID %d: %w", uid, err)
	}
	cred := &syscall.Credential{Uid: uid, Gid: uint32(gid)}
	for _, id := range ids {
		group, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("parse supplementary job GID: %w", err)
		}
		cred.Groups = append(cred.Groups, uint32(group))
	}
	return cred, nil
}

func monitor(dir string, cmd *exec.Cmd, group Identity, deadline time.Time) (Result, error) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	limit := time.NewTimer(time.Until(deadline))
	defer limit.Stop()
	limitReached := limit.C
	var state, message string
	var killAt time.Time
	for {
		exited, err := childExited(group.PID)
		if err != nil {
			return Result{}, err
		}
		if exited {
			live, err := groupHasLiveMembers(group.PID, os.Getpid())
			if err != nil {
				return Result{}, err
			}
			if !live {
				break
			}
		}
		now := time.Now()
		if state == "" {
			stop, err := cancelled(dir)
			if err != nil {
				return Result{}, err
			}
			switch {
			case stop:
				state, message = api.Cancelled, "job cancelled"
			case !now.Before(deadline):
				state, message = api.TimedOut, "job exceeded its time limit"
			}
			if state != "" {
				if err := signalGroup(group.PID, unix.SIGTERM); err != nil {
					return Result{}, err
				}
				killAt = now.Add(termGrace)
			}
		}
		if state != "" && !now.Before(killAt) {
			break
		}
		select {
		case <-ticker.C:
		case <-limitReached:
			limitReached = nil
		}
	}
	// waitid with WNOWAIT leaves the leader's PID assigned until cmd.Wait.
	// Every group signal is sent before that PID can be recycled. The final
	// KILL covers a descendant fork racing with the /proc scan above.
	if err := signalGroup(group.PID, unix.SIGKILL); err != nil {
		return Result{}, err
	}
	waitErr := cmd.Wait()
	if err := reapGroup(group); err != nil {
		return Result{}, err
	}
	code, err := exitCode(cmd, waitErr)
	if err != nil {
		return Result{}, err
	}
	if state == "" {
		state = api.Succeeded
		if code != 0 {
			state = api.Failed
		}
	} else if code == 0 {
		code = 128 + int(unix.SIGTERM)
	}
	return Result{State: state, ExitCode: code, Message: message}, nil
}

func exitCode(cmd *exec.Cmd, err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return 0, err
	}
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok {
		return 0, errors.New("missing job wait status")
	}
	if status.Signaled() {
		return 128 + int(status.Signal()), nil
	}
	return status.ExitStatus(), nil
}
