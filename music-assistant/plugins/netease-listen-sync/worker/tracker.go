package main

import (
	"math"
	"time"
)

type policy struct {
	Mode    string `json:"mode"`
	Percent int    `json:"percent"`
	Seconds int    `json:"seconds"`
}

func (p policy) valid() bool {
	switch p.Mode {
	case "percent", "seconds", "either", "both":
		return p.Percent >= 1 && p.Percent <= 100 && p.Seconds >= 1 && p.Seconds <= 3600
	default:
		return false
	}
}

func (p policy) reached(heard int, duration float64) bool {
	byPercent := duration > 0 && float64(heard)*100 >= duration*float64(p.Percent)
	byTime := heard >= p.Seconds
	switch p.Mode {
	case "percent":
		return byPercent
	case "seconds":
		return byTime
	case "either":
		return byPercent || byTime
	case "both":
		return byPercent && byTime
	default:
		return false
	}
}

// MA reports the playhead, which can jump on a seek. No library URI,
// alternate mappings or credentials are part of the wire protocol.
type progress struct {
	Source   string  `json:"source"`
	Instance string  `json:"instance"`
	Player   string  `json:"player"`
	Track    string  `json:"track"`
	State    string  `json:"state"`
	Position int     `json:"position"`
	Duration float64 `json:"duration"`
}

type listen struct {
	instance, track  string
	at               time.Time
	position         int
	playing, claimed bool
	heard            time.Duration
}

type tracker struct {
	policy  policy
	players map[string]*listen
}

func newTracker(p policy) *tracker {
	return &tracker{policy: p, players: make(map[string]*listen)}
}

// observe returns a positive number of seconds at most once per play.
// The adapter submits it through the same provider that delivered the audio.
func (t *tracker) observe(e progress, now time.Time) int {
	if e.Source != "neteasecloudmusic" || e.Instance == "" || e.Player == "" || e.Track == "" ||
		e.Position < 0 || e.Duration < 0 || (e.State != "playing" && e.State != "paused" && e.State != "idle") {
		return 0
	}
	s := t.players[e.Player]
	if s == nil || s.instance != e.Instance || s.track != e.Track {
		// Never infer listening time from an isolated stop or a late pause.
		if e.State != "playing" {
			return 0
		}
		s = &listen{instance: e.Instance, track: e.Track}
		t.players[e.Player] = s
	}
	if e.State == "idle" {
		delete(t.players, e.Player)
	}
	if s.playing && e.Position > s.position {
		// Bound progress by monotonic time. Seeking forward cannot earn the
		// skipped interval, and time spent paused or stalled earns nothing.
		elapsed := now.Sub(s.at)
		advance := time.Duration(e.Position-s.position) * time.Second
		s.heard += min(advance, elapsed)
	}
	s.at, s.position, s.playing = now, e.Position, e.State == "playing"
	heard := int(s.heard.Round(time.Second) / time.Second)
	if e.Duration > 0 {
		heard = min(heard, int(math.Ceil(e.Duration)))
	}
	if s.claimed || heard <= 0 || !t.policy.reached(heard, e.Duration) {
		return 0
	}
	// Reserve this play for one submission, including any pre-send retries.
	// Subsequent progress must not start a second submission while it runs.
	s.claimed = true
	return heard
}
