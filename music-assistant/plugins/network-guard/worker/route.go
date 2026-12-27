package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

const (
	direct      = 0
	proxy       = 1
	maxAttempts = 3
	probeLimit  = 2 * time.Second
)

// Each file has one writer. Never expose a partially written checkpoint.
func saveAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type meter struct {
	second int64
	bytes  [2]int64
}

type route struct {
	policy                  policy
	mu                      sync.Mutex
	now                     func() time.Time
	state                   string
	until                   time.Time
	generation              uint64
	probing                 bool
	fallbackUntil           time.Time
	successes               int
	active, failures, total [2]int64
	since                   int64
	day, nextDay            int64
	usagePath               string
	saved                   dailyUsage
	usageWarning            bool
	history                 [bandwidth.LiveSeconds + 1]meter
}

func newRoute(state string, now func() time.Time, policy policy) *route {
	start := now()
	r := &route{policy: policy, state: state, now: now, since: start.Unix()}
	r.initUsage(start)
	if state == "" {
		return r
	}
	if data, err := os.ReadFile(state); err == nil {
		if t, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && t > 0 {
			r.until = time.Unix(t, 0)
		}
	}
	return r
}

func (r *route) switchLocked(delay time.Duration) {
	r.generation++
	r.fallbackUntil = time.Time{}
	r.successes = 0
	r.until = time.Time{}
	var stamp int64
	if delay > 0 {
		r.until = r.now().Add(delay)
		stamp = r.until.Unix()
	}
	if r.state != "" {
		if saveAtomic(r.state, []byte(strconv.FormatInt(stamp, 10))) != nil {
			fmt.Fprintln(os.Stderr, "Network Guard: 无法保存计时，重启后将重新判断")
		}
	}
}

func (r *route) count(path int, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.rolloverLocked(now)
	sec := now.Unix()
	bucket := &r.history[sec%int64(len(r.history))]
	if bucket.second != sec {
		*bucket = meter{second: sec}
	}
	bucket.bytes[path] += int64(n)
	r.total[path] += int64(n)
}

func (r *route) snapshot() bandwidth.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.rolloverLocked(now)
	history := bandwidth.Collect(now.Unix(), r.since, func(sec int64) [2]int64 {
		if b := r.history[sec%int64(len(r.history))]; b.second == sec {
			return b.bytes
		}
		return [2]int64{}
	})
	mode := "direct"
	var until int64
	if !r.until.IsZero() {
		mode = "proxy"
		until = r.until.Unix()
		if !now.Before(r.until) {
			mode = "probe"
		}
	}
	var retryAt int64
	if now.Before(r.fallbackUntil) {
		mode = "fallback"
		retryAt = r.fallbackUntil.Unix()
	}
	return bandwidth.Status{
		Mode: mode, RetryAt: retryAt, Probing: r.probing, Now: now.Unix(), Until: until,
		History: history, Since: r.since, Active: r.active, Total: r.total, Errors: r.failures,
		Successes: r.successes, Required: r.policy.required,
	}
}

type block struct {
	data  []byte
	total int64
	mime  string
}

type readBlock func(context.Context, int) (block, error)

var errNetwork = errors.New("network failure")

// A probe re-reads an already delivered block. Its lifetime is independent
// of the HTTP response, but bounded even when the user stops playback.
func (r *route) probeDirect(parent context.Context, gen uint64, read readBlock, size int, proxyTime time.Duration) {
	budget := min(probeLimit, max(500*time.Millisecond, proxyTime+proxyTime/4))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), budget)
	defer cancel()
	start := time.Now()
	b, err := read(ctx, direct)
	ok := err == nil && len(b.data) == size && ctx.Err() == nil && time.Since(start) <= budget
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probing = false
	r.active[direct]--
	if gen != r.generation {
		return
	}
	if !ok {
		if errors.Is(err, errNetwork) || ctx.Err() != nil {
			r.failures[direct]++
		}
		r.switchLocked(r.policy.recheck)
		return
	}
	r.successes++
	if r.successes >= r.policy.required {
		r.switchLocked(0)
	}
}

// Keep the playback path on the proxy until background checks finish.
// If the proxy itself fails, do not pay its timeout on every subsequent block.
func (r *route) fetch(ctx context.Context, sample bool, read readBlock) (block, error) {
	r.mu.Lock()
	gen := r.generation
	path := direct
	if !r.until.IsZero() && !r.now().Before(r.fallbackUntil) {
		path = proxy
	}
	r.mu.Unlock()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return block{}, err
		}
		r.mu.Lock()
		r.active[path]++
		r.mu.Unlock()
		sub, cancel := context.WithTimeout(ctx, r.policy.timeout)
		start := time.Now()
		result, err := read(sub, path)
		elapsed := time.Since(start)
		cancel()
		r.mu.Lock()
		r.active[path]--
		if ctx.Err() != nil {
			r.mu.Unlock()
			return block{}, ctx.Err()
		}
		if err == nil {
			if path == proxy && gen == r.generation && sample && !r.probing &&
				!r.until.IsZero() && !r.now().Before(r.until) && len(result.data) >= 64<<10 {
				r.probing = true
				r.active[direct]++
				go r.probeDirect(ctx, gen, read, len(result.data), elapsed)
			}
			r.mu.Unlock()
			return result, nil
		}
		if !errors.Is(err, errNetwork) {
			r.mu.Unlock()
			return block{}, err
		}
		r.failures[path]++
		if gen == r.generation {
			switch {
			case path == proxy:
				r.successes = 0
				r.fallbackUntil = r.now().Add(r.policy.fallback)
				r.generation++
			case r.until.IsZero():
				r.switchLocked(r.policy.hold)
			case !r.fallbackUntil.IsZero():
				r.fallbackUntil = time.Time{}
				r.generation++
			}
			gen = r.generation
		}
		r.mu.Unlock()
		path = 1 - path
	}
	return block{}, errNetwork
}
