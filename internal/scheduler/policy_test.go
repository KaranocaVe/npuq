package scheduler

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
)

func TestChoose(t *testing.T) {
	cards := []api.Card{{ID: 1, State: "reserved"}, {ID: 2, State: "free"}, {ID: 4, State: "unknown"}, {ID: 6, State: "free"}}
	tests := []struct {
		name   string
		job    api.Job
		want   string
		reason string
	}{
		{"all or none", api.Job{Cards: 3}, "[]", "unknown"},
		{"available in order", api.Job{Cards: 2}, "[2 6]", ""},
		{"exact reserved", api.Job{Cards: 2, Requested: []int{1, 2}}, "[]", "requested"},
		{"exact available", api.Job{Cards: 1, Requested: []int{6}}, "[6]", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			devices, why := choose(tc.job, cards)
			if fmt.Sprint(devices) != tc.want || !strings.Contains(why, tc.reason) {
				t.Fatalf("devices=%v, reason=%q", devices, why)
			}
		})
	}
}

func TestReserveAtomicAndRequestIDsScoped(t *testing.T) {
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	spec := api.Submit{Cards: 1, Mode: "masked", Dir: "/tmp", Argv: []string{"true"}, TimeLimit: time.Minute, RequestID: "run"}
	a, err := s.insert(1000, "a", spec)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.insert(1000, "a", spec)
	if err != nil || again.ID != a.ID || again.Spec == nil {
		t.Fatalf("retry=%+v, err=%v", again, err)
	}
	b, err := s.insert(1001, "b", spec)
	if err != nil || b.ID <= a.ID {
		t.Fatalf("second=%+v, err=%v", b, err)
	}
	spec.Argv = []string{"false"}
	if _, err := s.insert(1000, "a", spec); err == nil {
		t.Fatal("conflicting idempotency key accepted")
	}
	head, err := s.head()
	if err != nil || head.ID != a.ID {
		t.Fatalf("head=%+v, err=%v", head, err)
	}
	a.State, a.Devices = api.Starting, []int{4}
	if err := s.reserve(a); err != nil {
		t.Fatal(err)
	}
	b.State, b.Devices = api.Starting, []int{2, 4}
	if err := s.reserve(b); err == nil {
		t.Fatal("overlapping reservation accepted")
	}
	held, err := s.reservations()
	if err != nil || len(held) != 1 || held[4] != a.ID {
		t.Fatalf("reservations=%v, err=%v", held, err)
	}
	head, err = s.head()
	if err != nil || head.ID != b.ID {
		t.Fatalf("head after rollback=%+v, err=%v", head, err)
	}
}
