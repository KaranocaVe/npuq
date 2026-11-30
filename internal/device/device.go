// Package device reads Ascend logical IDs, health and process occupancy.
package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type State struct {
	Health              string
	Busy                bool
	Known               bool
	BackgroundProcesses int
}

type location struct{ card, chip int }

type Monitor struct {
	executable string
	mapping    map[int]location
	background map[location][]func(int) bool
}

func Open(ctx context.Context, executable string) (*Monitor, error) {
	out, err := run(ctx, executable, "info", "-m")
	if err != nil {
		return nil, err
	}
	mapping, err := parseMapping(out)
	if err != nil {
		return nil, err
	}
	return &Monitor{executable: executable, mapping: mapping}, nil
}

func (m *Monitor) IDs() []int {
	list := make([]int, 0, len(m.mapping))
	for id := range m.mapping {
		list = append(list, id)
	}
	slices.Sort(list)
	return list
}

func (m *Monitor) Probe(ctx context.Context) (map[int]State, error) {
	out, err := run(ctx, m.executable, "info")
	if err != nil {
		return nil, err
	}
	return parseInfo(out, m.mapping, m.background), nil
}

// AllowBackground exempts matching processes on one logical device from occupancy.
func (m *Monitor) AllowBackground(id int, match func(pid int) bool) error {
	loc, ok := m.mapping[id]
	if !ok {
		return fmt.Errorf("background process refers to unknown device %d", id)
	}
	if m.background == nil {
		m.background = make(map[location][]func(int) bool)
	}
	m.background[loc] = append(m.background[loc], match)
	return nil
}

func run(ctx context.Context, executable string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	// Some Ascend containers mount the driver libraries without adding
	// them to the loader cache. A sudo-launched scheduler has no CANN shell.
	const driverLibraries = "/usr/local/Ascend/driver/lib64/common:/usr/local/Ascend/driver/lib64/driver:/usr/local/Ascend/driver/lib64"
	libraryPath := driverLibraries
	if extra := os.Getenv("LD_LIBRARY_PATH"); extra != "" {
		libraryPath += ":" + extra
	}
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LD_LIBRARY_PATH="+libraryPath)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var fatal *exec.ExitError
		if errors.As(err, &fatal) && len(fatal.Stderr) > 0 {
			detail := strings.TrimSpace(string(fatal.Stderr[:min(len(fatal.Stderr), 512)]))
			return "", fmt.Errorf("npu-smi %s: %w: %s", strings.Join(args, " "), err, detail)
		}
		return "", fmt.Errorf("npu-smi %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

func parseMapping(data string) (map[int]location, error) {
	mapping := map[int]location{}
	seen := map[location]bool{}
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(strings.ReplaceAll(line, "|", " "))
		if len(fields) < 4 {
			continue
		}
		card, cErr := strconv.Atoi(fields[0])
		chip, pErr := strconv.Atoi(fields[1])
		id, iErr := strconv.Atoi(fields[2])
		if cErr != nil || pErr != nil || iErr != nil || card < 0 || chip < 0 || id < 0 {
			continue
		}
		loc := location{card, chip}
		if _, exists := mapping[id]; exists || seen[loc] {
			return nil, errors.New("duplicate Ascend card or logical ID in npu-smi mapping")
		}
		mapping[id] = loc
		seen[loc] = true
	}
	if len(mapping) == 0 {
		return nil, errors.New("no Ascend logical devices found in npu-smi mapping")
	}
	return mapping, nil
}

var noProcessRow = regexp.MustCompile(`(?i)^no running processes found in npu\s+(\d+)$`)

func parseInfo(data string, mapping map[int]location, background map[location][]func(int) bool) map[int]State {
	health := map[int]string{}
	busy := map[int]bool{}
	reported := map[int]bool{}
	allowed := map[location]int{}
	inProcesses := false
	for _, line := range strings.Split(data, "\n") {
		fields := pipeFields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) >= 3 && strings.EqualFold(fields[1], "process id") && strings.EqualFold(fields[2], "process name") {
			inProcesses = true
			continue
		}
		index := strings.Fields(fields[0])
		if inProcesses {
			if match := noProcessRow.FindStringSubmatch(fields[0]); match != nil {
				card, err := strconv.Atoi(match[1])
				if err == nil {
					reported[card] = true
				}
			} else if len(index) == 2 && len(fields) >= 4 {
				card, cardErr := strconv.Atoi(index[0])
				chip, chipErr := strconv.Atoi(index[1])
				pid, pidErr := strconv.Atoi(fields[1])
				if cardErr == nil && chipErr == nil && pidErr == nil && pid > 0 {
					reported[card] = true
					loc := location{card, chip}
					matched := slices.ContainsFunc(background[loc], func(match func(int) bool) bool { return match(pid) })
					if matched {
						allowed[loc]++
						continue
					}
					busy[card] = true
				}
			}
		} else if len(index) >= 2 && len(fields) >= 2 {
			card, err := strconv.Atoi(index[0])
			if err != nil || fields[1] == "" {
				continue
			}
			if prev := health[card]; prev == "" || strings.EqualFold(prev, "OK") {
				health[card] = fields[1]
			}
		}
	}
	result := make(map[int]State, len(mapping))
	for id, loc := range mapping {
		h := health[loc.card]
		result[id] = State{
			Health:              h,
			Busy:                busy[loc.card],
			Known:               h != "" && reported[loc.card],
			BackgroundProcesses: allowed[loc],
		}
	}
	return result
}

func pipeFields(line string) []string {
	parts := strings.Split(strings.TrimSpace(line), "|")
	if len(parts) < 3 || parts[0] != "" || parts[len(parts)-1] != "" {
		return nil
	}
	fields := parts[1 : len(parts)-1]
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	return fields
}
