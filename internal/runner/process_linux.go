package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type procStat struct {
	state     string
	group     int
	session   int
	threads   int
	startTime uint64
}

func (p procStat) dead() bool {
	return p.threads <= 1 && (p.state == "Z" || p.state == "X" || p.state == "x")
}

func bootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if id == "" {
		return "", errors.New("empty Linux boot ID")
	}
	return id, nil
}

func readProcStat(pid int) (procStat, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return procStat{}, err
	}
	// The comm field is parenthesized and can contain spaces and parentheses.
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return procStat{}, fmt.Errorf("invalid proc stat for PID %d", pid)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return procStat{}, fmt.Errorf("incomplete proc stat for PID %d", pid)
	}
	group, groupErr := strconv.Atoi(fields[2])
	session, sessionErr := strconv.Atoi(fields[3])
	threads, threadErr := strconv.Atoi(fields[17])
	start, startErr := strconv.ParseUint(fields[19], 10, 64)
	if err := errors.Join(groupErr, sessionErr, threadErr, startErr); err != nil {
		return procStat{}, fmt.Errorf("decode proc stat for PID %d: %w", pid, err)
	}
	return procStat{state: fields[0], group: group, session: session, threads: threads, startTime: start}, nil
}

func processIdentity(pid int) (Identity, error) {
	boot, err := bootID()
	if err != nil {
		return Identity{}, err
	}
	stat, err := readProcStat(pid)
	if err != nil {
		return Identity{}, err
	}
	if stat.dead() || stat.group != pid {
		return Identity{}, fmt.Errorf("PID %d did not start as a live process-group leader", pid)
	}
	return Identity{BootID: boot, PID: pid, StartTime: stat.startTime}, nil
}

func Alive(id Identity) bool {
	boot, err := bootID()
	if err != nil || id.PID <= 0 || id.BootID != boot {
		return false
	}
	alive, err := processAlive(id)
	return err == nil && alive
}

func processAlive(id Identity) (bool, error) {
	stat, err := readProcStat(id.PID)
	if processGone(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return stat.startTime == id.StartTime && stat.group == id.PID && stat.session == id.PID && !stat.dead(), nil
}

// Quiescent reports whether no workload from this launch can still execute
// in its original process group. It does not send signals during recovery.
// The result is conservative if an unrelated group has recycled the PGID.
func Quiescent(dir string, supervisor Identity) (bool, error) {
	boot, err := bootID()
	if err != nil {
		return false, err
	}
	if supervisor != (Identity{}) {
		if supervisor.PID <= 0 || supervisor.BootID == "" {
			return false, errors.New("invalid supervisor identity")
		}
		if supervisor.BootID != boot {
			return true, nil
		}
		alive, err := processAlive(supervisor)
		if err != nil || alive {
			return false, err
		}
	}
	var group Identity
	err = readJSON(dir, groupFile, &group)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if group.PID <= 0 || group.BootID == "" {
		return false, errors.New("invalid job process-group identity")
	}
	if group.BootID != boot {
		return true, nil
	}
	return groupGone(group)
}

func processGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH)
}

func groupGone(group Identity) (bool, error) {
	stat, err := readProcStat(group.PID)
	if err == nil && stat.startTime != group.StartTime {
		// Linux reserves the process-group ID until its last member leaves.
		return true, nil
	}
	if err != nil && !processGone(err) {
		return false, err
	}
	err = unix.Kill(-group.PID, 0)
	switch {
	case errors.Is(err, unix.ESRCH):
		return true, nil
	case err == nil, errors.Is(err, unix.EPERM):
		return false, nil
	default:
		return false, err
	}
}

func childExited(pid int) (bool, error) {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("check job exit: %w", err)
		}
		return info.Signo != 0, nil
	}
}

func groupHasLiveMembers(group, session int) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == group {
			continue
		}
		stat, err := readProcStat(pid)
		if processGone(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if stat.group == group && stat.session == session && !stat.dead() {
			return true, nil
		}
	}
	return false, nil
}

func signalGroup(group int, signal unix.Signal) error {
	err := unix.Kill(-group, signal)
	if err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("signal job process group: %w", err)
	}
	return nil
}

func reapGroup(group Identity) error {
	for {
		pid, err := unix.Wait4(-group.PID, nil, unix.WNOHANG, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil && !errors.Is(err, unix.ECHILD) {
			return fmt.Errorf("reap job process group: %w", err)
		}
		if pid > 0 {
			continue
		}
		gone, err := groupGone(group)
		if err != nil || gone {
			return err
		}
		time.Sleep(pollInterval)
	}
}
