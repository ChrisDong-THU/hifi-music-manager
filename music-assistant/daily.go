package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

type dailyUsage struct {
	Day   int64    `json:"midnight"`
	Total [2]int64 `json:"bytes"`
}

func (r *route) initUsage(now time.Time) {
	r.day = bandwidth.Midnight(now)
	r.nextDay = r.day + 86400
	if r.state == "" {
		return
	}
	r.usagePath = filepath.Join(filepath.Dir(r.state), "tidal_guard_usage.json")
	data, err := os.ReadFile(r.usagePath)
	if os.IsNotExist(err) {
		return
	}
	var saved dailyUsage
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Total[0] < 0 || saved.Total[1] < 0 {
		fmt.Fprintln(os.Stderr, "Network Guard: 无法读取今日流量，将从零开始统计")
		return
	}
	if saved.Day == r.day {
		r.total = saved.Total
	}
	r.saved = saved
}

// Check both reads and writes, so midnight also works while playback is idle.
func (r *route) rolloverLocked(now time.Time) {
	if sec := now.Unix(); sec >= r.nextDay || sec < r.day {
		r.day = bandwidth.Midnight(now)
		r.nextDay = r.day + 86400
		r.total = [2]int64{}
	}
}

// Called serially by the worker loop. Keep disk writes off the streaming path.
func (r *route) saveUsage() {
	r.mu.Lock()
	r.rolloverLocked(r.now())
	current := dailyUsage{Day: r.day, Total: r.total}
	r.mu.Unlock()
	if r.usagePath == "" || current == r.saved {
		return
	}
	data, err := json.Marshal(current)
	if err != nil || saveAtomic(r.usagePath, data) != nil {
		if !r.usageWarning {
			fmt.Fprintln(os.Stderr, "Network Guard: 今日流量保存失败，重启后可能缺少部分统计")
			r.usageWarning = true
		}
		return
	}
	r.usageWarning = false
	r.saved = current
}
