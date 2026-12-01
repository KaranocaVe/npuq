package scheduler

import (
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func historyFixture(t *testing.T) *store {
	t.Helper()
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func addHistoryJob(t *testing.T, s *store, uid uint32, state string, finish time.Time) int64 {
	t.Helper()
	r, err := s.insert(uid, "fixture", api.Submit{Cards: 1, Argv: []string{"private command"}})
	if err != nil {
		t.Fatal(err)
	}
	r.State, r.Message = state, "private message"
	if !finish.IsZero() {
		r.FinishedAt = &finish
	}
	if err := s.save(r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestHistoryFiltersAndStableCursor(t *testing.T) {
	s := historyFixture(t)
	finish := time.Date(2026, 11, 30, 7, 8, 9, 0, time.UTC)
	earliest := addHistoryJob(t, s, 1000, api.Succeeded, finish.Add(-time.Minute))
	newest := addHistoryJob(t, s, 2000, api.Cancelled, finish.Add(time.Minute))
	tieLow := addHistoryJob(t, s, 1000, api.Failed, finish)
	tieHigh := addHistoryJob(t, s, 2000, api.Failed, finish)
	addHistoryJob(t, s, 1000, api.Running, time.Time{})

	first, err := s.history(t.Context(), 1000, &api.HistoryQuery{Limit: 2})
	if err != nil || len(first.Jobs) != 2 || first.Jobs[0].ID != newest || first.Jobs[1].ID != tieHigh || first.NextID != tieHigh {
		t.Fatalf("first page %+v, err=%v", first, err)
	}
	// A new completion above the cursor must not move or duplicate the second page.
	addHistoryJob(t, s, 1000, api.Succeeded, finish.Add(2*time.Minute))
	second, err := s.history(t.Context(), 1000, &api.HistoryQuery{BeforeID: first.NextID, Limit: 2})
	if err != nil || len(second.Jobs) != 2 || second.Jobs[0].ID != tieLow || second.Jobs[1].ID != earliest || second.NextID != 0 {
		t.Fatalf("second page %+v, err=%v", second, err)
	}
	mine, err := s.history(t.Context(), 1000, &api.HistoryQuery{Mine: true, State: api.Failed})
	if err != nil || len(mine.Jobs) != 1 || mine.Jobs[0].ID != tieLow {
		t.Fatalf("mine %+v, err=%v", mine, err)
	}
	for _, page := range []*api.HistoryPage{first, second, mine} {
		for _, job := range page.Jobs {
			if job.Spec != nil || job.Message != "" {
				t.Fatalf("private fields in history: %+v", job)
			}
		}
	}
	for _, invalid := range []*api.HistoryQuery{{State: api.Running}, {Limit: 101}, {BeforeID: -1}} {
		if _, err := s.history(t.Context(), 1000, invalid); err == nil {
			t.Fatalf("accepted invalid query %+v", invalid)
		}
	}
}

func TestOutcomeTrendWindowsAndScope(t *testing.T) {
	s := historyFixture(t)
	now := time.Date(2026, 11, 30, 7, 8, 9, 401000000, time.UTC)
	addHistoryJob(t, s, 1000, api.Succeeded, now.Add(-24*time.Hour))
	addHistoryJob(t, s, 2000, api.Failed, now.Add(-20*time.Hour))
	addHistoryJob(t, s, 1000, api.Cancelled, now.Add(-4*time.Hour-time.Millisecond))
	addHistoryJob(t, s, 2000, api.TimedOut, now.Add(-4*time.Hour))
	addHistoryJob(t, s, 1000, api.Lost, now)
	addHistoryJob(t, s, 1000, api.Succeeded, now.Add(-25*time.Hour))
	addHistoryJob(t, s, 1000, api.Succeeded, now.Add(time.Second))
	addHistoryJob(t, s, 1000, api.Queued, time.Time{})

	day, err := s.outcomeTrend(t.Context(), 1000, &api.StatsWindow{Days: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.OutcomeCounts{{Succeeded: 1}, {Failed: 1}, {}, {}, {Cancelled: 1}, {TimedOut: 1, Lost: 1}}
	if len(day.Buckets) != len(want) {
		t.Fatalf("unexpected buckets: %+v", day.Buckets)
	}
	for i, bucket := range day.Buckets {
		if bucket.OutcomeCounts != want[i] || bucket.End.Sub(bucket.Start) != 4*time.Hour {
			t.Fatalf("bucket %d: %+v, want %+v", i, bucket, want[i])
		}
	}
	week, err := s.outcomeTrend(t.Context(), 1000, &api.StatsWindow{Days: 7, Mine: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	b := week.Buckets
	if len(b) != 7 || b[0].OutcomeCounts != (api.OutcomeCounts{}) ||
		b[5].OutcomeCounts != (api.OutcomeCounts{Succeeded: 1}) ||
		b[6].OutcomeCounts != (api.OutcomeCounts{Succeeded: 1, Cancelled: 1, Lost: 1}) {
		t.Fatalf("unexpected personal week: %+v", b)
	}
}
