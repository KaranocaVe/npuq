package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func TestCardStatsScopeAndRuntime(t *testing.T) {
	s := historyFixture(t)
	now := time.Date(2026, 12, 1, 10, 12, 52, 500000000, time.UTC)
	add := func(uid uint32, state string, ids []int, started, finished time.Duration) {
		t.Helper()
		r, err := s.insert(uid, "fixture", api.Submit{Devices: []int{3}})
		if err != nil {
			t.Fatal(err)
		}
		r.State, r.Devices = state, ids
		if started != 0 {
			at := now.Add(started)
			r.StartedAt = &at
		}
		if finished != 0 {
			at := now.Add(finished)
			r.FinishedAt = &at
		}
		if err := s.save(r); err != nil {
			t.Fatal(err)
		}
	}
	// The multi-card job crosses the left boundary of the 24-hour window.
	add(1000, api.Succeeded, []int{0, 5}, -26*time.Hour, -23*time.Hour)
	add(1000, api.Running, []int{0}, -2*time.Hour, 0)
	add(2000, api.TimedOut, []int{5}, -9*time.Hour, -6*time.Hour)
	add(1000, api.Failed, []int{5}, 0, -5*time.Hour)
	// Requested-only, unreconciled starting, and future records contribute nothing.
	add(1000, api.Cancelled, nil, 0, -1*time.Hour)
	add(1000, api.Starting, []int{2}, 0, 0)
	add(1000, api.Succeeded, []int{3}, -2*time.Hour, time.Hour)
	add(1000, api.Lost, []int{6}, -48*time.Hour, -45*time.Hour)

	check := func(uid uint32, query api.StatsWindow, want []api.DeviceStats) {
		t.Helper()
		got, err := s.cardStats(t.Context(), uid, &query, now)
		if err != nil || !slices.Equal(got.Devices, want) {
			t.Fatalf("uid=%d query=%+v: got %+v, want %+v, err=%v", uid, query, got, want, err)
		}
	}
	check(1000, api.StatsWindow{Days: 1}, []api.DeviceStats{
		{ID: 0, Runtime: 3 * time.Hour, OutcomeCounts: api.OutcomeCounts{Succeeded: 1}},
		{ID: 5, Runtime: 4 * time.Hour, OutcomeCounts: api.OutcomeCounts{Succeeded: 1, Failed: 1, TimedOut: 1}},
	})
	check(1000, api.StatsWindow{Days: 7, Mine: true}, []api.DeviceStats{
		{ID: 0, Runtime: 5 * time.Hour, OutcomeCounts: api.OutcomeCounts{Succeeded: 1}},
		{ID: 5, Runtime: 3 * time.Hour, OutcomeCounts: api.OutcomeCounts{Succeeded: 1, Failed: 1}},
		{ID: 6, Runtime: 3 * time.Hour, OutcomeCounts: api.OutcomeCounts{Lost: 1}},
	})
	check(2000, api.StatsWindow{Days: 1, Mine: true}, []api.DeviceStats{
		{ID: 5, Runtime: 3 * time.Hour, OutcomeCounts: api.OutcomeCounts{TimedOut: 1}},
	})
	check(3000, api.StatsWindow{Days: 1, Mine: true}, nil)
	if _, err := s.cardStats(t.Context(), 1000, &api.StatsWindow{Days: 2}, now); err == nil {
		t.Fatal("accepted unsupported lookback")
	}
}
