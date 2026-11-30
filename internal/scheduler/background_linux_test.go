package scheduler

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundMatchesExactProcess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "keepalive.sh")
	if err := os.WriteFile(script, []byte("echo ready\nread value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	id, rule, err := parseBackground(fmt.Sprintf("0:%d:%s:%s", os.Geteuid(), exe, script))
	if err != nil || id != 0 {
		t.Fatalf("parse background: device=%d err=%v", id, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, script)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		cmd.Wait()
	}()
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("background process readiness: %q, %v", line, err)
	}
	pid := cmd.Process.Pid
	if !rule.matches(pid) {
		t.Fatal("did not match live background process")
	}
	for _, wrong := range []backgroundProcess{
		{uid: rule.uid + 1, exe: exe, script: script},
		{uid: rule.uid, exe: "/elsewhere/sh", script: script},
		{uid: rule.uid, exe: exe, script: script + ".other"},
	} {
		if wrong.matches(pid) {
			t.Fatalf("matched unexpected process: %+v", wrong)
		}
	}
}
