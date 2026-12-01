package device

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const mappingFixture = `npu-smi 25.5.0
+-----------------+----------------+----------------+----------------+
| NPU ID          | Chip ID        | Chip Logic ID  | Chip Name      |
+-----------------+----------------+----------------+----------------+
| 0               | 0              | 0              | Ascend 910B3   |
| 0               | 1              | -              | Mcu            |
| 1               | 0              | 9              | Ascend 910B3   |
+-----------------+----------------+----------------+----------------+
`

const infoFixture = `+-----------------+--------------+------+
| NPU ID          | Chip Name    | Health |
+-----------------+--------------+------+
| 0     910B3     | OK           | ... |
| 1     910B3     | Warning      | ... |
+-----------------+--------------+------+
| NPU Chip        | Process id   | Process name | Process memory(MB) |
+-----------------+--------------+--------------+--------------------+
| 0       0       | 56593        | python3      | 119                |
| No running processes found in NPU 1 |
`

func TestMonitorWithFixtureCommand(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "npu-smi")
	script := "#!/bin/sh\nif [ \"$1\" = info ] && [ \"$2\" = -m ]; then cat " + filepath.Join(d, "mapping") + "; else cat " + filepath.Join(d, "info") + "; fi\n"
	if err := os.WriteFile(filepath.Join(d, "mapping"), []byte(mappingFixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "info"), []byte(infoFixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.IDs(); !reflect.DeepEqual(got, []int{0, 9}) {
		t.Fatalf("IDs=%v", got)
	}
	states, err := m.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if states[0] != (State{Health: "OK", Busy: true, Known: true}) {
		t.Fatalf("state 0=%+v", states[0])
	}
	if states[9] != (State{Health: "Warning", Busy: false, Known: true}) {
		t.Fatalf("state 9=%+v", states[9])
	}
}

func TestMissingProcessSectionIsUnknown(t *testing.T) {
	got := parseInfo("| 0 910B3 | OK |\n", map[int]location{0: {0, 0}}, nil)
	if got[0].Known {
		t.Fatalf("expected unknown: %+v", got[0])
	}
}

func TestMissingCardProcessRowIsUnknown(t *testing.T) {
	states := parseInfo(infoFixture, map[int]location{8: {8, 0}, 9: {1, 0}}, nil)
	if states[8].Known || !states[9].Known {
		t.Fatalf("unexpected process status: %+v", states)
	}
}

func TestMissingProcessRowWithHealthIsUnknown(t *testing.T) {
	data := "| 8 910B3 | OK | ... |\n" + infoFixture
	states := parseInfo(data, map[int]location{8: {8, 0}}, nil)
	if states[8].Known {
		t.Fatalf("unexpected process status: %+v", states)
	}
}

func TestBackgroundProcessOnlyExemptsMatchingDeviceAndPID(t *testing.T) {
	mapping := map[int]location{0: {0, 0}, 9: {1, 0}}
	background := map[location][]func(int) bool{{0, 0}: {func(pid int) bool { return pid == 56593 }}}
	assert := func(info string, wantBusy0, wantBusy9 bool) {
		t.Helper()
		states := parseInfo(info, mapping, background)
		if state := states[0]; !state.Known || state.Busy != wantBusy0 || state.BackgroundProcesses != 1 {
			t.Fatalf("unexpected card 0 state: %+v", state)
		}
		if state := states[9]; !state.Known || state.Busy != wantBusy9 || state.BackgroundProcesses != 0 {
			t.Fatalf("unexpected card 9 state: %+v", state)
		}
	}
	assert(infoFixture, false, false)
	assert(infoFixture+"| 0  0 | 56594 | python3 | 119 |\n", true, false)
	assert(infoFixture+"| 1  0 | 56593 | python3 | 119 |\n", false, true)
}

func TestAscendTelemetryUsesLogicalChipIDs(t *testing.T) {
	info := `| NPU Name | Health | Power(W) Temp(C) Hugepages-Usage(page) |
| Chip | Bus-Id | AICore(%) Memory-Usage(MB) HBM-Usage(MB) |
| 0 910B3 | OK | 88.2 34 0 / 0 |
| 0 | 0000:0E:00.0 | 0 0 / 0 3519 / 65536 |
| 1 | 0000:0E:00.1 | 72 0 / 0 48512 / 65536 |
| 1 910B3 | Warning | N/A N/A 0 / 0 |
| 0 | 0000:10:00.0 | N/A 0 / 0 0 / 0 |
| NPU Chip | Process id | Process name | Process memory(MB) |
| No running processes found in NPU 0 |
| No running processes found in NPU 1 |
`
	states := parseInfo(info, map[int]location{4: {0, 0}, 9: {0, 1}, 6: {1, 0}}, nil)
	first, second := states[4].Telemetry, states[9].Telemetry
	if first == nil || first.CorePercent == nil || *first.CorePercent != 0 ||
		first.Temperature == nil || *first.Temperature != 34 || first.HBM == nil ||
		first.HBM.UsedMiB != 3519 || first.HBM.TotalMiB != 65536 {
		t.Fatalf("incorrect first chip telemetry: %+v", first)
	}
	if second == nil || second.CorePercent == nil || *second.CorePercent != 72 ||
		second.Temperature == nil || *second.Temperature != 34 || second.HBM == nil || second.HBM.UsedMiB != 48512 {
		t.Fatalf("incorrect second chip telemetry: %+v", second)
	}
	if states[6].Telemetry != nil || !states[6].Known || states[6].Health != "Warning" || states[4].Busy {
		t.Fatalf("telemetry affected scheduling state: %+v", states)
	}
}
