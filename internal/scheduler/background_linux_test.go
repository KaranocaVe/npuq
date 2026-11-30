package scheduler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBackgroundMatchesExactProcess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "keepalive.sh")
	if err := os.WriteFile(script, []byte("read value\n"), 0600); err != nil {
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
	cmd := exec.Command(exe, script)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		cmd.Wait()
	}()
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
