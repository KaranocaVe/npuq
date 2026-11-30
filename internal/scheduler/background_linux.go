package scheduler

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type backgroundProcess struct {
	uid    uint32
	exe    string
	script string
}

func parseBackground(entry string) (int, backgroundProcess, error) {
	parts := strings.SplitN(entry, ":", 4)
	invalid := fmt.Errorf("invalid --background-process %q: expected DEVICE:UID:EXE:SCRIPT with absolute paths", entry)
	if len(parts) != 4 {
		return 0, backgroundProcess{}, invalid
	}
	id, idErr := strconv.Atoi(parts[0])
	uid, uidErr := strconv.ParseUint(parts[1], 10, 32)
	if idErr != nil || id < 0 || uidErr != nil || !filepath.IsAbs(parts[2]) || !filepath.IsAbs(parts[3]) {
		return 0, backgroundProcess{}, invalid
	}
	return id, backgroundProcess{uid: uint32(uid), exe: filepath.Clean(parts[2]), script: filepath.Clean(parts[3])}, nil
}

func (p backgroundProcess) matches(pid int) bool {
	// Pin the process directory so proc reads cannot switch to a reused PID.
	proc, err := os.OpenRoot(filepath.Join("/proc", strconv.Itoa(pid)))
	if err != nil {
		return false
	}
	defer proc.Close()
	info, err := proc.Stat(".")
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != p.uid {
		return false
	}
	exe, err := proc.Readlink("exe")
	if err != nil || exe != p.exe {
		return false
	}
	cmdline, err := proc.Open("cmdline")
	if err != nil {
		return false
	}
	defer cmdline.Close()
	data, err := io.ReadAll(io.LimitReader(cmdline, 64<<10))
	if err != nil {
		return false
	}
	args := bytes.SplitN(data, []byte{0}, 3)
	return len(args) == 3 && string(args[1]) == p.script
}
