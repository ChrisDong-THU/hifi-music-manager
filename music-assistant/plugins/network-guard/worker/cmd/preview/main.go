// Run from the worker directory with go run ./cmd/preview. This standalone server
// reads the dashboard on each refresh and never connects to a real upstream.
package main

import (
	"encoding/json"
	"log"
	"math"
	"net/http"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

const (
	cycle    = bandwidth.LiveSeconds
	failover = 165
	probe    = cycle - 12
)

var started = time.Now().Unix() - cycle + 60

func traffic(t int64) [2]int64 {
	phase := t % cycle
	x := float64(phase) / 2.5
	mbps := 5.1 + 1.6*math.Sin(x*.21) + 1.2*math.Cos(x*.4) + .55*math.Sin(x*.89) + .35*math.Sin(float64(phase)*.71)
	if phase >= failover-16 && phase < failover {
		mbps *= float64(failover-1-phase) / 16
	}
	if phase >= failover && phase < probe {
		return [2]int64{0, int64((mbps + 1.3) * 125000)}
	}
	if phase >= probe {
		return [2]int64{int64(mbps * 65000), int64(mbps * 60000)}
	}
	return [2]int64{int64(mbps * 125000), 0}
}

func status(now int64) bandwidth.Status {
	elapsed := now - started + 2*cycle
	phase := elapsed % cycle
	base := now - phase
	var total [2]int64
	secondsToday := now - bandwidth.Midnight(time.Unix(now, 0))
	// Repeat a fixed trace so history and counters agree for all viewers.
	history := bandwidth.Collect(now, started-2*cycle, func(sec int64) [2]int64 {
		t := elapsed - (now - sec)
		row := traffic(t)
		for j, b := range row {
			// Count today's occurrences of this second in the repeating trace.
			if age := now - sec; age <= secondsToday {
				total[j] += b * (1 + (secondsToday-age)/cycle)
			}
		}
		return row
	})
	mode, until, successes := "direct", int64(0), int64(0)
	active := [2]int64{1, 0}
	errors := [2]int64{elapsed / cycle, 0}
	if phase >= failover {
		mode, until, active = "proxy", base+probe, [2]int64{0, 1}
		errors[0]++
	}
	if phase >= probe {
		mode, successes, active = "probe", (phase-probe)/4, [2]int64{1, 1}
	}
	return bandwidth.Status{
		Demo: true, Probing: mode == "probe", Ready: true, Hooks: bandwidth.Hooks{Dash: true, File: true}, Protocol: "http",
		Now: now, Mode: mode, Until: until, Successes: int(successes), Required: 3,
		History: history, Since: started - 2*cycle, Total: total, Active: active, Errors: errors,
	}
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, "web/index.html")
	})
	mux.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		http.ServeFile(w, r, "web/favicon.svg")
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(status(time.Now().Unix()))
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:18098", mux))
}
