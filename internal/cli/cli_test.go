package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/spf13/cobra"
)

func TestSubmitPreservesArgvAndSocketFlagWins(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	spec := &api.Submit{
		Devices: []int{3, 6}, Mode: "explicit", TimeLimit: 20 * time.Minute,
		RequestID: "profile-42", EnvScript: "./cann-env.sh", Dir: cwd,
		Argv: []string{"./profile.sh", "--socket", "program socket", "", "--json", "$(pwd)"},
	}
	socket := scriptedSocket(t, exchange{
		request: api.Request{Op: "submit", Submit: spec},
		reply:   api.Response{Job: &api.Job{ID: 42, State: api.Queued}},
	})
	t.Setenv("NPUQ_SOCKET", filepath.Join(t.TempDir(), "unused.sock"))
	stdout, stderr, err := execute(t, New("test", nil, nil), "submit",
		"--socket", socket, "--devices=3,6", "--device-mode", "explicit", "--time-limit=20m",
		"--request-id", "profile-42", "--env-script", "./cann-env.sh", "--",
		"./profile.sh", "--socket", "program socket", "", "--json", "$(pwd)")
	if err != nil || stdout != "42\n" || stderr != "" {
		t.Fatalf("submit returned stdout %q, stderr %q, error %v", stdout, stderr, err)
	}
}

func TestSubmitRejectsInvalidFlagCombinations(t *testing.T) {
	t.Setenv("NPUQ_SOCKET", filepath.Join(t.TempDir(), "unused.sock"))
	testCases := []struct {
		name string
		args []string
		want string
	}{
		{"no separator", []string{"--cards=1", "--time-limit=1m", "echo"}, "provide the job command after --"},
		{"no command", []string{"--cards=1", "--time-limit=1m", "--"}, "provide the job command after --"},
		{"no cards", []string{"--time-limit=1m", "--", "echo"}, "provide exactly one"},
		{"both card flags", []string{"--cards=1", "--devices=3", "--time-limit=1m", "--", "echo"}, "provide exactly one"},
		{"no time limit", []string{"--cards=1", "--", "echo"}, "provide a positive --time-limit"},
		{"explicit by count", []string{"--cards=1", "--device-mode=explicit", "--time-limit=1m", "--", "echo"}, "explicit requires --devices"},
		{"duplicate cards", []string{"--devices=3,3", "--time-limit=1m", "--", "echo"}, "duplicate device ID 3"},
		{"conflicting scripts", []string{"--cards=1", "--time-limit=1m", "--no-env", "--env-script=a.sh", "--", "echo"}, "are mutually exclusive"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := execute(t, New("test", nil, nil), append([]string{"submit"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("submit returned %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestQueueUsesEnvironmentSocketAndReturnsJSON(t *testing.T) {
	queue := &api.Queue{
		Jobs:  []api.Job{{ID: 42, State: api.Queued, Owner: "alice", Cards: 2, WaitReason: "waiting for devices"}},
		Cards: []api.Card{{ID: 3, State: "available"}},
	}
	t.Setenv("NPUQ_SOCKET", scriptedSocket(t, exchange{
		request: api.Request{Op: "queue"},
		reply:   api.Response{Queue: queue},
	}))
	stdout, stderr, err := execute(t, New("test", nil, nil), "queue", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("queue returned stderr %q, error %v", stderr, err)
	}
	var got api.Queue
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || !reflect.DeepEqual(got, *queue) {
		t.Fatalf("queue returned %q, decoded as %+v, error %v", stdout, got, err)
	}
}

func TestStatusCancelAndLogs(t *testing.T) {
	status := &api.Job{ID: 42, State: api.Running, Owner: "alice", Cards: 1, Devices: []int{3}}
	cancelled := *status
	cancelled.Message = "cancellation requested"
	socket := scriptedSocket(t,
		exchange{api.Request{Op: "status", JobID: 42}, api.Response{Job: status}},
		exchange{api.Request{Op: "cancel", JobID: 42}, api.Response{Job: &cancelled}},
		exchange{api.Request{Op: "logs", JobID: 42, Tail: 12}, api.Response{Log: "output\nlast line", Truncated: true}},
		exchange{api.Request{Op: "logs", JobID: 42, Tail: 100}, api.Response{}},
	)
	t.Setenv("NPUQ_SOCKET", socket)
	stdout, _, err := execute(t, New("test", nil, nil), "status", "42")
	if err != nil || !strings.Contains(stdout, "alice") || !strings.Contains(stdout, "running") {
		t.Fatalf("status returned stdout %q, error %v", stdout, err)
	}
	stdout, _, err = execute(t, New("test", nil, nil), "cancel", "42", "--json")
	var got api.Job
	if decodeErr := json.Unmarshal([]byte(stdout), &got); err != nil || decodeErr != nil || !reflect.DeepEqual(got, cancelled) {
		t.Fatalf("cancel returned stdout %q, error %v, JSON decode error %v", stdout, err, decodeErr)
	}
	stdout, stderr, err := execute(t, New("test", nil, nil), "logs", "42", "--tail", "12")
	if err != nil || stdout != "output\nlast line" || !strings.Contains(stderr, "size limit") {
		t.Fatalf("logs returned stdout %q, stderr %q, error %v", stdout, stderr, err)
	}
	stdout, stderr, err = execute(t, New("test", nil, nil), "logs", "42", "--json")
	if err != nil || stdout != "{\"log\":\"\",\"truncated\":false}\n" || stderr != "" {
		t.Fatalf("logs returned stdout %q, stderr %q, error %v", stdout, stderr, err)
	}
}

func TestWaitReturnsJobExitCodeAndJSON(t *testing.T) {
	request := api.Request{Op: "status", JobID: 42}
	exit := 17
	socket := scriptedSocket(t,
		exchange{request, api.Response{Job: &api.Job{ID: 42, State: api.Running}}},
		exchange{request, api.Response{Job: &api.Job{ID: 42, State: api.Failed, ExitCode: &exit}}},
	)
	stdout, stderr, err := execute(t, New("test", nil, nil), "--socket", socket, "wait", "42", "--interval=1ms", "--json")
	if ExitCode(err) != 17 || stderr != "" {
		t.Fatalf("wait returned stderr %q and error %v with exit code %d", stderr, err, ExitCode(err))
	}
	var job api.Job
	if err := json.Unmarshal([]byte(stdout), &job); err != nil || job.State != api.Failed || job.ExitCode == nil || *job.ExitCode != exit {
		t.Fatalf("wait returned %q, decoded as %+v, error %v", stdout, job, err)
	}
}

func TestWaitTimeoutStopsPolling(t *testing.T) {
	socket := scriptedSocket(t, exchange{
		request: api.Request{Op: "status", JobID: 42},
		reply:   api.Response{Job: &api.Job{ID: 42, State: api.Queued}},
	})
	stdout, _, err := execute(t, New("test", nil, nil), "wait", "42", "--socket", socket, "--timeout=100ms", "--interval=10s")
	if ExitCode(err) != 124 || !strings.Contains(err.Error(), "timed out waiting") || stdout != "" {
		t.Fatalf("wait returned stdout %q, error %v and exit code %d", stdout, err, ExitCode(err))
	}
}

func TestHelpAndCompletionShells(t *testing.T) {
	for _, name := range []string{"submit", "queue", "status", "cancel", "logs", "wait", "doctor", "serve", "completion"} {
		stdout, _, err := execute(t, New("test", nil, nil), name, "--help")
		if err != nil || !strings.Contains(stdout, "Examples:") || !strings.Contains(stdout, "npuq "+name) {
			t.Fatalf("help for %s returned %q, error %v", name, stdout, err)
		}
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		stdout, _, err := execute(t, New("test", nil, nil), "completion", shell)
		if err != nil || !strings.Contains(stdout, "npuq") || !strings.Contains(stdout, "__complete") {
			t.Fatalf("completion for %s did not generate a script, error %v", shell, err)
		}
	}
}

func TestServerAndDoctorCallbacks(t *testing.T) {
	t.Setenv("NPUQ_SOCKET", "test.sock")
	wantServe := ServeOptions{Socket: "test.sock", StateDir: "/var/lib/npuq", Group: "npuq", Devices: "auto", Exclude: "0", Background: []string{"1:1000:/usr/bin/python3.11:/srv/keepalive.py"}, PollInterval: 2 * time.Second}
	serve := func(_ context.Context, opts ServeOptions) error {
		if !reflect.DeepEqual(opts, wantServe) {
			t.Errorf("serve options %+v, want %+v", opts, wantServe)
		}
		return nil
	}
	doctor := func(_ context.Context, opts DoctorOptions, out io.Writer) error {
		want := DoctorOptions{Socket: "other.sock", NPUSMI: "/bin/npu-smi"}
		if opts != want {
			t.Errorf("doctor options %+v, want %+v", opts, want)
		}
		_, err := io.WriteString(out, "device available\n")
		return err
	}
	if _, _, err := execute(t, New("test", serve, doctor), "serve", "--exclude=0", "--background-process=1:1000:/usr/bin/python3.11:/srv/keepalive.py"); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := execute(t, New("test", serve, doctor), "doctor", "--socket=other.sock", "--npu-smi=/bin/npu-smi")
	if err != nil || stdout != "device available\n" {
		t.Fatalf("doctor returned stdout %q, error %v", stdout, err)
	}
}

func execute(t *testing.T, cmd *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return stdout.String(), stderr.String(), err
}

type exchange struct {
	request api.Request
	reply   api.Response
}

// scriptedSocket uses a short directory name because Unix socket paths are bounded.
func scriptedSocket(t *testing.T, exchanges ...exchange) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "npuq-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, exchange := range exchanges {
			conn, err := listener.Accept()
			if err != nil {
				t.Errorf("did not receive %s request: %v", exchange.request.Op, err)
				return
			}
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			var got api.Request
			if err := json.NewDecoder(conn).Decode(&got); err != nil || !reflect.DeepEqual(got, exchange.request) {
				t.Errorf("received request %+v with spec %+v, want %+v with spec %+v, error %v", got, got.Submit, exchange.request, exchange.request.Submit, err)
			}
			if err := json.NewEncoder(conn).Encode(exchange.reply); err != nil {
				t.Errorf("send %s reply: %v", exchange.request.Op, err)
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return path
}
