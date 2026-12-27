package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestConditions(t *testing.T) {
	for _, tc := range []struct {
		mode                 string
		long, short, unknown bool
	}{
		{"percent", false, true, false},
		{"seconds", true, false, true},
		{"either", true, true, true},
		{"both", false, false, false},
	} {
		p := policy{Mode: tc.mode, Percent: 90, Seconds: 180}
		if !p.valid() || p.reached(179, 200) || !p.reached(180, 200) ||
			p.reached(180, 300) != tc.long || p.reached(90, 100) != tc.short ||
			p.reached(180, 0) != tc.unknown {
			t.Errorf("incorrect boundary for %s", tc.mode)
		}
	}
}

func event() progress {
	return progress{Source: "neteasecloudmusic", Instance: "ncm1", Player: "room", Track: "123", State: "playing", Duration: 100}
}

func TestSeekAndPause(t *testing.T) {
	tr := newTracker(policy{"seconds", 90, 45})
	e := event()
	for _, step := range []struct {
		at, position int
		state        string
		want         int
	}{
		{0, 0, "playing", 0},
		{10, 65, "playing", 0}, // forward seek only earns 10s
		{20, 75, "paused", 0},
		{100, 75, "playing", 0},
		{120, 75, "playing", 0}, // stalled
		{121, 5, "playing", 0},  // rewind
		{145, 29, "playing", 0},
		{147, 31, "playing", 46},
		{150, 34, "paused", 0},
		{165, 34, "playing", 0},
		{180, 49, "idle", 0},
		{181, 49, "idle", 0},
		{182, 0, "playing", 0}, // a new listen
		{227, 45, "idle", 45},
	} {
		e.Position, e.State = step.position, step.state
		if got := tr.observe(e, time.Unix(int64(step.at), 0)); got != step.want {
			t.Errorf("at %d got %d, want %d", step.at, got, step.want)
		}
	}
	if len(tr.players) != 0 {
		t.Fatal("ended session retained")
	}
}

func TestOnlyActualNetEaseStreams(t *testing.T) {
	for _, src := range []string{"webdav", "tidal", "library", "neteasecloudmusic_scrobble", ""} {
		tr := newTracker(policy{"percent", 90, 180})
		e := event()
		e.Source = src
		tr.observe(e, time.Unix(0, 0))
		e.Position = 98
		if tr.observe(e, time.Unix(98, 0)) != 0 || len(tr.players) != 0 {
			t.Errorf("tracked source %q", src)
		}
	}
}

func TestIndependentPlayersAndSources(t *testing.T) {
	tr := newTracker(policy{"percent", 90, 180})
	a, b := event(), event()
	b.Player = "kitchen"
	tr.observe(a, time.Unix(0, 0))
	tr.observe(b, time.Unix(5, 0))
	a.Position, b.Position = 90, 90
	a.Instance = "ncm2"
	if tr.observe(a, time.Unix(90, 0)) != 0 {
		t.Fatal("credited another account")
	}
	if tr.observe(b, time.Unix(95, 0)) != 90 {
		t.Fatal("lost independent play")
	}
	a.Position, a.Track = 0, "234"
	tr.observe(a, time.Unix(96, 0))
	old := a
	old.Track, old.State, old.Position = "123", "idle", 100
	if tr.observe(old, time.Unix(97, 0)) != 0 {
		t.Fatal("stale stop credited")
	}
	a.Position, a.State = 90, "idle"
	if tr.observe(a, time.Unix(186, 0)) != 90 {
		t.Fatal("stale stop cleared current play")
	}
}

func TestWorker(t *testing.T) {
	input := `{"mode":"percent","percent":90,"seconds":180}
{"source":"neteasecloudmusic","instance":"account","player":"one","track":"42","state":"playing","position":0,"duration":100}
{"source":"neteasecloudmusic","instance":"account","player":"one","track":"42","state":"idle","position":90,"duration":100}
`
	var output bytes.Buffer
	at := time.Unix(0, 0)
	err := run(strings.NewReader(input), &output, func() time.Time { at = at.Add(90 * time.Second); return at })
	if err != nil || output.String() != "\"ready\"\n0\n90\n" {
		t.Fatal(output.String(), err)
	}
}

func TestBadInputFailsClosed(t *testing.T) {
	for _, s := range []string{
		"", "{}",
		`{"mode":"all","percent":90,"seconds":180}`,
		`{"mode":"both","percent":101,"seconds":180}`,
		`{"mode":"either","percent":90,"seconds":0}`,
		`{"mode":"percent","percent":90,"seconds":180} {}`,
		`{"mode":"percent","percent":90,"seconds":180}
{"cookie":"private"}`,
	} {
		var output bytes.Buffer
		err := run(strings.NewReader(s), &output, time.Now)
		if err == nil || strings.Contains(err.Error()+output.String(), "private") {
			t.Fatal("bad input accepted or logged")
		}
	}
}
