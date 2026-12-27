package main

import (
	"path/filepath"
	"testing"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

func TestDailyUsage(t *testing.T) {
	// Shanghai New Year, with a worker running in UTC.
	now := time.Date(2026, 12, 31, 15, 59, 58, 0, time.UTC)
	clock := func() time.Time { return now }
	state := filepath.Join(t.TempDir(), "state")
	r := testRoute(state, clock)
	r.count(direct, 14)
	r.count(proxy, 27)
	r.saveUsage()
	r = testRoute(state, clock)
	if r.total != [2]int64{14, 27} {
		t.Fatalf("lost daily counters on restart: %v", r.total)
	}
	now = now.Add(time.Second)
	r.count(proxy, 8)
	r.until = now.Add(r.policy.hold)
	now = now.Add(time.Second)
	s := r.snapshot()
	if s.Total != [2]int64{} || s.Mode != "proxy" {
		t.Fatalf("midnight: totals %v, mode %v", s.Total, s.Mode)
	}
	if s.History[bandwidth.LiveSeconds-1][proxy] != 8 {
		t.Fatal("midnight erased the rolling chart")
	}
	if testRoute(state, clock).total != [2]int64{} {
		t.Fatal("loaded the previous day's checkpoint")
	}
	r.count(proxy, 20)
	now = now.Add(48 * time.Hour)
	r.count(direct, 9)
	if r.total != [2]int64{9, 0} {
		t.Fatalf("first request after idle days: %v", r.total)
	}
}
