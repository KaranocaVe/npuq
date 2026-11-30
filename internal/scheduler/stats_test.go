package scheduler

import (
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func TestQueueStatsWindowAndStates(t *testing.T) {
	dir := t.TempDir()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 30, 7, 8, 9, 0, time.UTC)
	add := func(state string, submitted time.Time, started, finished *time.Time) {
		t.Helper()
		r, err := s.insert(1000, "fixture", api.Submit{Cards: 1})
		if err != nil {
			t.Fatal(err)
		}
		r.State, r.SubmittedAt, r.StartedAt, r.FinishedAt = state, submitted, started, finished
		if err := s.save(r); err != nil {
			t.Fatal(err)
		}
	}
	activeStart := now.Add(-time.Minute)
	finished := now.Add(-time.Hour)
	old := now.Add(-25 * time.Hour)
	future := now.Add(time.Minute)
	add(api.Running, activeStart.Add(-12*time.Second), &activeStart, nil)
	add(api.Succeeded, finished.Add(-8*time.Second), &finished, &finished)
	add(api.Failed, finished, nil, &finished)
	add(api.Cancelled, finished, nil, &finished)
	add(api.TimedOut, finished, nil, &finished)
	add(api.Lost, finished, nil, &finished)
	add(api.Succeeded, old, &old, &old)
	add(api.Succeeded, future, &future, &future)
	add(api.Queued, finished, nil, nil)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stats, err := s.queueStats(now)
	if err != nil {
		t.Fatal(err)
	}
	want := api.QueueStats{Succeeded: 1, Failed: 1, Cancelled: 1, TimedOut: 1, Lost: 1, Started: 2, MeanWait: 10 * time.Second}
	if *stats != want {
		t.Fatalf("stats=%+v, want %+v", *stats, want)
	}
	stats, err = s.queueStats(now.Add(72 * time.Hour))
	if err != nil || *stats != (api.QueueStats{}) {
		t.Fatalf("empty stats=%+v err=%v", stats, err)
	}
}
