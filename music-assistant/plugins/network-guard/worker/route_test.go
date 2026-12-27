package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func request(t *testing.T, r *route, sample bool, paths ...int) {
	t.Helper()
	i := 0
	_, err := r.fetch(t.Context(), sample, func(ctx context.Context, p int) (block, error) {
		if i >= len(paths) || p != paths[i] {
			t.Fatalf("attempt %d path %d, want %v", i, p, paths)
		}
		i++
		if i < len(paths) {
			return block{}, errNetwork
		}
		return block{data: make([]byte, 64<<10)}, nil
	})
	if err != nil || i != len(paths) {
		t.Fatalf("attempts %d, err %v", i, err)
	}
}

func TestFailoverRestartAndRecovery(t *testing.T) {
	now := time.Unix(10000, 0)
	clock := func() time.Time { return now }
	state := filepath.Join(t.TempDir(), "state")
	r := testRoute(state, clock)
	request(t, r, true, direct, proxy)
	if got := r.until.Sub(now); got != 30*time.Minute {
		t.Fatalf("proxy hold = %v, want 30 minutes", got)
	}
	now = now.Add(30*time.Minute - time.Second)
	r = testRoute(state, clock)
	request(t, r, true, proxy)
	now = now.Add(time.Second)
	if r.snapshot().Mode != "probe" {
		t.Fatal("direct probe not armed at 30 minutes")
	}
	request(t, r, false, proxy)
	checkProbe(t, r, errNetwork)
	if r.snapshot().Mode != "proxy" || r.until.Sub(now) != 5*time.Minute {
		t.Fatal("failed probe did not keep proxy")
	}
	now = now.Add(299 * time.Second)
	request(t, r, true, proxy)
	now = now.Add(time.Second)
	for i := 0; i < 3; i++ {
		if r.snapshot().Mode != "probe" {
			t.Fatal("premature reset")
		}
		checkProbe(t, r, nil)
	}
	if testRoute(state, clock).snapshot().Mode != "direct" {
		t.Fatal("state not cleared")
	}
}

func waitProbe(t *testing.T, r *route) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for r.snapshot().Probing {
		if time.Now().After(deadline) {
			t.Fatal("probe stuck")
		}
		time.Sleep(time.Millisecond)
	}
}

func checkProbe(t *testing.T, r *route, failure error) {
	t.Helper()
	b, err := r.fetch(t.Context(), true, func(ctx context.Context, p int) (block, error) {
		if p == proxy {
			return block{data: make([]byte, 64<<10), mime: "proxy"}, nil
		}
		return block{data: make([]byte, 64<<10)}, failure
	})
	if err != nil || b.mime != "proxy" {
		t.Fatal("playback waited on direct result")
	}
	waitProbe(t, r)
}

func TestSingleProbe(t *testing.T) {
	r := testRoute("", time.Now)
	r.until = time.Now().Add(-time.Minute)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	requestCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, err := r.fetch(requestCtx, true, func(ctx context.Context, p int) (block, error) {
		if p == proxy {
			return block{data: make([]byte, 64<<10), mime: "proxy"}, nil
		}
		close(entered)
		select {
		case <-release:
			return block{data: make([]byte, 64<<10)}, nil
		case <-ctx.Done():
			return block{}, errNetwork
		}
	})
	cancel()
	if err != nil || b.mime != "proxy" {
		t.Fatal("expected proxy result")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no probe")
	}
	request(t, r, true, proxy)
	select {
	case release <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("probe cancelled or playback blocked")
	}
	waitProbe(t, r)
	if r.successes != 1 {
		t.Fatal("expected one successful background check")
	}
}

func TestCancelAndProxyOutage(t *testing.T) {
	r := testRoute("", time.Now)
	ctx, cancel := context.WithCancel(t.Context())
	_, err := r.fetch(ctx, true, func(context.Context, int) (block, error) { cancel(); return block{}, errNetwork })
	if !errors.Is(err, context.Canceled) || !r.until.IsZero() {
		t.Fatal("cancelled playback triggered proxy")
	}
	request(t, r, true, direct, proxy, direct)
	if r.snapshot().Mode != "fallback" {
		t.Fatal("proxy outage hidden")
	}
	request(t, r, true, direct)
	request(t, r, true, direct, proxy)
	request(t, r, true, proxy)
}

func TestProxyCooldown(t *testing.T) {
	now := time.Unix(20000, 0)
	r := testRoute("", func() time.Time { return now })
	r.until = now.Add(r.policy.hold)
	request(t, r, true, proxy, direct)
	now = now.Add(29 * time.Second)
	request(t, r, true, direct)
	now = now.Add(time.Second)
	request(t, r, true, proxy)
	if r.until.Sub(now) != r.policy.hold-30*time.Second {
		t.Fatal("changed hold deadline")
	}
}

func TestStalledProbeDoesNotStarvePlayer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRoute("", time.Now)
		r.until = time.Now().Add(-time.Second)
		start := time.Now()
		b, err := r.fetch(t.Context(), true, func(ctx context.Context, p int) (block, error) {
			if p == proxy {
				return block{data: make([]byte, 512<<10)}, nil
			}
			<-ctx.Done()
			return block{}, errNetwork
		})
		synctest.Wait()
		if err != nil || len(b.data) != 512<<10 || !r.snapshot().Probing || !time.Now().Equal(start) {
			t.Fatal("direct timeout blocked player")
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if r.snapshot().Mode != "proxy" || r.failures != [2]int64{1, 0} {
			t.Fatal("incorrect recovery state")
		}
	})
}

func TestLateProbeCannotOverrideProxyOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRoute("", time.Now)
		r.until = time.Now().Add(-time.Second)
		r.policy.required = 1
		release := make(chan struct{})
		_, err := r.fetch(t.Context(), true, func(_ context.Context, p int) (block, error) {
			if p == direct {
				<-release
			}
			return block{data: make([]byte, 64<<10)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		request(t, r, true, proxy, direct)
		close(release)
		synctest.Wait()
		state := r.snapshot()
		if state.Mode != "fallback" || state.Probing || state.Successes != 0 || state.Active != [2]int64{} {
			t.Fatal("late probe overwrote the new route or leaked counters")
		}
	})
}
