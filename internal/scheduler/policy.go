package scheduler

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/KaranocaVe/npuq/internal/api"
)

func listIDs(value string) ([]int, error) {
	if value == "" {
		return nil, nil
	}
	ids := []int{}
	for _, item := range strings.Split(value, ",") {
		id, err := strconv.Atoi(strings.TrimSpace(item))
		if err != nil || id < 0 || slices.Contains(ids, id) {
			return nil, fmt.Errorf("invalid or duplicate device ID %q", item)
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func validate(spec *api.Submit, eligible []int) error {
	if spec == nil {
		return errors.New("missing job specification")
	}
	if spec.Cards < 0 || (spec.Cards == 0) == (len(spec.Devices) == 0) {
		return errors.New("specify exactly one of --cards or --devices")
	}
	if spec.Cards > len(eligible) {
		return fmt.Errorf("requested %d devices, pool has %d", spec.Cards, len(eligible))
	}
	slices.Sort(spec.Devices)
	for i, id := range spec.Devices {
		if !slices.Contains(eligible, id) || i > 0 && id == spec.Devices[i-1] {
			return fmt.Errorf("unavailable or duplicate device ID %d", id)
		}
	}
	if spec.Mode == "" {
		spec.Mode = "masked"
	}
	switch spec.Mode {
	case "masked":
	case "explicit":
		if len(spec.Devices) == 0 {
			return errors.New("explicit device mode requires --devices")
		}
	default:
		return errors.New("device mode must be masked or explicit")
	}
	if spec.TimeLimit <= 0 || len(spec.Argv) == 0 || spec.Argv[0] == "" {
		return errors.New("a command and a positive --time-limit are required")
	}
	if !filepath.IsAbs(spec.Dir) || strings.ContainsRune(spec.Dir, 0) {
		return errors.New("job directory must be an absolute path")
	}
	spec.Dir = filepath.Clean(spec.Dir)
	if spec.NoEnv && spec.EnvScript != "" {
		return errors.New("--no-env and --env-script are mutually exclusive")
	}
	if strings.ContainsRune(spec.EnvScript, 0) {
		return errors.New("invalid environment script path")
	}
	if spec.EnvScript != "" && !filepath.IsAbs(spec.EnvScript) {
		spec.EnvScript = filepath.Join(spec.Dir, spec.EnvScript)
	}
	for _, arg := range spec.Argv {
		if strings.ContainsRune(arg, 0) {
			return errors.New("command arguments cannot contain NUL")
		}
	}
	if len(spec.RequestID) > 256 || strings.ContainsRune(spec.RequestID, 0) {
		return errors.New("request ID must be at most 256 bytes and cannot contain NUL")
	}
	return nil
}

func choose(job api.Job, cards []api.Card) ([]int, string) {
	selected := []int{}
	unknown := false
	for _, card := range cards {
		if len(job.Requested) != 0 && !slices.Contains(job.Requested, card.ID) {
			continue
		}
		if card.State == "unknown" {
			unknown = true
		}
		if card.State == "free" {
			selected = append(selected, card.ID)
		}
	}
	if len(selected) >= job.Cards {
		return selected[:job.Cards], ""
	}
	if unknown {
		return nil, "device status unknown"
	}
	if len(job.Requested) != 0 {
		return nil, "waiting for the requested devices"
	}
	return nil, fmt.Sprintf("waiting for %d devices (%d free)", job.Cards, len(selected))
}
