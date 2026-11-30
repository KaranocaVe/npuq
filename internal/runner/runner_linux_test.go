package runner

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "__supervise" {
		if err := Supervise(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLaunchGateAndEnvironment(t *testing.T) {
	for _, mode := range []string{"masked", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			env := "export ASCEND_RT_VISIBLE_DEVICES=99 ASCEND_DEVICE_ID=7 NPUQ_DEVICE_IDS=8\nset -- altered\ncd /\n"
			if err := os.WriteFile(filepath.Join(cwd, "env script.sh"), []byte(env), 0o600); err != nil {
				t.Fatal(err)
			}
			job := filepath.Join(t.TempDir(), "job")
			arg := "line one; $(false)\nline two"
			spec := Spec{
				UID: uint32(os.Geteuid()), Dir: cwd, EnvScript: "env script.sh", Mode: mode,
				Devices: []int{6, 3}, TimeLimit: 5 * time.Second,
				Argv: []string{"/bin/bash", "-c", `touch started; printf '%s\n' "$PWD" "${ASCEND_RT_VISIBLE_DEVICES-unset}" "${ASCEND_DEVICE_ID-unset}" "$NPUQ_DEVICE_IDS" "$@"`, "command", arg, ""},
			}
			launch, err := New(job, spec)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(launch.Abort)
			if !Alive(launch.Identity) {
				t.Fatal("supervisor is not live behind the gate")
			}
			time.Sleep(2 * pollInterval)
			if _, err := os.Stat(filepath.Join(cwd, "started")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("command ran before the gate opened: %v", err)
			}
			if err := launch.Release(); err != nil {
				t.Fatal(err)
			}
			if got := awaitResult(t, job); got.State != "succeeded" || got.ExitCode != 0 {
				t.Fatalf("job result %+v, log %q", got, readLog(t, job))
			}
			mask := "3,6"
			if mode == "explicit" {
				mask = "unset"
			}
			want := strings.Join([]string{cwd, mask, "unset", "3,6", arg, "", ""}, "\n")
			if got := readLog(t, job); got != want {
				t.Fatalf("job log %q, want %q", got, want)
			}
			for _, privatePath := range []string{job, LogPath(job), filepath.Join(job, specFile)} {
				info, err := os.Stat(privatePath)
				if err != nil || info.Mode().Perm()&0o077 != 0 {
					t.Fatalf("accessible job state at %s: %v, %v", privatePath, info, err)
				}
			}
		})
	}
}

func TestAbortNeverStartsCommand(t *testing.T) {
	job := filepath.Join(t.TempDir(), "job")
	launch, err := New(job, shellSpec(t.TempDir(), "echo should-not-run", 5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	launch.Abort()
	waitUntil(t, func() bool { return !Alive(launch.Identity) })
	if got := readLog(t, job); got != "" {
		t.Fatalf("command log %q", got)
	}
	if _, err := ReadResult(job); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected result: %v", err)
	}
	if quiet, err := Quiescent(job, launch.Identity); err != nil || !quiet {
		t.Fatalf("aborted launch quiescence = %t, %v", quiet, err)
	}
}

func TestWaitForBackgroundDescendant(t *testing.T) {
	job := filepath.Join(t.TempDir(), "job")
	start(t, job, shellSpec(t.TempDir(), `(sleep 0.4; echo child-finished) & exit 0`, 3*time.Second))
	if got := awaitResult(t, job); got.State != "succeeded" || readLog(t, job) != "child-finished\n" {
		t.Fatalf("result %+v, log %q", got, readLog(t, job))
	}
}

func TestTimeLimit(t *testing.T) {
	job := filepath.Join(t.TempDir(), "job")
	start(t, job, shellSpec(t.TempDir(), "exec sleep 2", 35*time.Millisecond))
	if got := awaitResult(t, job); got.State != "timed_out" || got.ExitCode != 143 {
		t.Fatalf("result %+v, log %q", got, readLog(t, job))
	}
}

func TestCancelKillsGroup(t *testing.T) {
	job := filepath.Join(t.TempDir(), "job")
	cwd := t.TempDir()
	launch := start(t, job, shellSpec(cwd, `trap '' TERM; sleep 10 & echo "$!" > ready; wait`, 15*time.Second))
	waitUntil(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(cwd, "ready"))
		return len(data) > 0
	})
	if err := Cancel(job); err != nil {
		t.Fatal(err)
	}
	if got := awaitResult(t, job); got.State != "cancelled" || got.ExitCode != 137 {
		t.Fatalf("result %+v, log %q", got, readLog(t, job))
	}
	waitUntil(t, func() bool { return !Alive(launch.Identity) })
	if quiet, err := Quiescent(job, launch.Identity); err != nil || !quiet {
		t.Fatalf("cancelled launch quiescence = %t, %v", quiet, err)
	}
}

func TestWorkDirAndCredentialsAfterDroppingRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root to launch as a separate account")
	}
	account, err := user.Lookup("nobody")
	if err != nil {
		t.Skipf("separate test account unavailable: %v", err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.MkdirTemp("/tmp", "npuq-runner-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(cwd) })
	spec := shellSpec(cwd, `id -u; id -g; id -G; echo "$HOME"`, 5*time.Second)
	spec.UID = uint32(uid)
	denied := filepath.Join(t.TempDir(), "job")
	start(t, denied, spec)
	if got := awaitResult(t, denied); got.State != "failed" || got.ExitCode != 125 {
		t.Fatalf("result %+v in inaccessible cwd, log %q", got, readLog(t, denied))
	}
	if err := os.Chmod(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(t.TempDir(), "job")
	start(t, allowed, spec)
	if got := awaitResult(t, allowed); got.State != "succeeded" || got.ExitCode != 0 {
		t.Fatalf("result %+v in accessible cwd, log %q", got, readLog(t, allowed))
	}
	lines := strings.Split(strings.TrimRight(readLog(t, allowed), "\n"), "\n")
	groups, err := account.GroupIds()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(groups)
	if len(lines) != 4 || lines[0] != account.Uid || lines[1] != account.Gid || lines[3] != account.HomeDir {
		t.Fatalf("job identity and home %q, want %s, %s, %s", lines, account.Uid, account.Gid, account.HomeDir)
	}
	got := strings.Fields(lines[2])
	slices.Sort(got)
	if !slices.Equal(got, groups) {
		t.Fatalf("job groups %v, want %v", got, groups)
	}
}

func TestDeadSupervisorWithLiveGroup(t *testing.T) {
	job := filepath.Join(t.TempDir(), "job")
	cwd := t.TempDir()
	// Become the orphan's reaper so this test also works in a PID namespace
	// with a PID 1 that does not collect orphaned zombies.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0) })
	launch := start(t, job, shellSpec(cwd, `touch ready; exec sleep 10`, 15*time.Second))
	waitUntil(t, func() bool { _, err := os.Stat(filepath.Join(cwd, "ready")); return err == nil })
	var group Identity
	if err := readJSON(job, groupFile, &group); err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(launch.Identity.PID, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return !Alive(launch.Identity) })
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = unix.Kill(group.PID, unix.SIGKILL)
			_, _ = unix.Wait4(group.PID, nil, 0, nil)
		}
	})
	if quiet, err := Quiescent(job, launch.Identity); err != nil || quiet {
		t.Fatalf("orphan launch quiescence = %t, %v while group is live", quiet, err)
	}
	if err := unix.Kill(group.PID, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Wait4(group.PID, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	reaped = true
	if quiet, err := Quiescent(job, launch.Identity); err != nil || !quiet {
		t.Fatalf("orphan launch quiescence = %t, %v after group exit", quiet, err)
	}
}

func shellSpec(cwd, script string, limit time.Duration) Spec {
	return Spec{
		UID: uint32(os.Geteuid()), Dir: cwd, NoEnv: true, Mode: "masked", Devices: []int{1},
		Argv: []string{"/bin/bash", "-c", script}, TimeLimit: limit,
	}
}

func start(t *testing.T, job string, spec Spec) *Launch {
	t.Helper()
	launch, err := New(job, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(launch.Abort)
	if err := launch.Release(); err != nil {
		t.Fatal(err)
	}
	return launch
}

func awaitResult(t *testing.T, job string) Result {
	t.Helper()
	var result Result
	waitUntil(t, func() bool {
		value, err := ReadResult(job)
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		result = value
		return true
	})
	return result
}

func waitUntil(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for job state")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readLog(t *testing.T, job string) string {
	t.Helper()
	data, err := os.ReadFile(LogPath(job))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
