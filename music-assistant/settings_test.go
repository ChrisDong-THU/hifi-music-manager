package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func testSettings() settings {
	return settings{TidalEnabled: true, MetadataEnabled: true, ArchiveEnabled: true,
		HoldMinutes: 30, RecheckMinutes: 5,
		Required: 3, FallbackSeconds: 30, TimeoutMS: 5500}
}

func testRoute(state string, now func() time.Time) *route {
	return newRoute(state, now, testSettings().policy())
}

func TestProviderOptions(t *testing.T) {
	input := testSettings()
	input.Listen = "192.168.0.2:8098"
	input.TidalEnabled = false
	input.Proxy = "socks5://localhost:9000"
	input.HoldMinutes = 2
	input.RecheckMinutes = 1
	input.Required = 1
	input.FallbackSeconds = 7
	input.TimeoutMS = 1200
	cfg, err := loadSettings(strings.NewReader(optionsLine(t, input)))
	if err != nil {
		t.Fatal(err)
	}
	subnet, err := cfg.subnet()
	if err != nil || subnet.String() != "192.168.0.0/24" || cfg.Listen != "192.168.0.2:8098" {
		t.Fatal("invalid monitor settings", err)
	}
	p, err := cfg.proxyURL()
	if err != nil || p.Scheme != "socks5" || p.Port() != "9000" {
		t.Fatal("proxy option not applied", err)
	}
	now := time.Unix(3000, 0)
	if cfg.TidalEnabled || !cfg.MetadataEnabled {
		t.Fatal("independent switches not applied")
	}
	r := newRoute("", func() time.Time { return now }, cfg.policy())
	request(t, r, true, direct, proxy)
	if r.until.Sub(now) != 2*time.Minute || r.policy.timeout != 1200*time.Millisecond {
		t.Fatal("incorrect hold or timeout")
	}
	now = r.until
	checkProbe(t, r, errNetwork)
	if r.until.Sub(now) != time.Minute {
		t.Fatal("incorrect recheck")
	}
	now = r.until
	checkProbe(t, r, nil)
	if r.snapshot().Mode != "direct" {
		t.Fatal("one successful probe should restore direct")
	}
	request(t, r, true, direct, proxy, direct)
	if r.fallbackUntil.Sub(now) != 7*time.Second {
		t.Fatal("incorrect proxy fallback")
	}
}

func optionsLine(t *testing.T, cfg settings) string {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(data) + "\n"
}

func TestOptionalSettings(t *testing.T) {
	cfg, err := loadSettings(strings.NewReader(optionsLine(t, testSettings())))
	if err != nil || cfg.Proxy != "http://127.0.0.1:7890" || !strings.HasSuffix(cfg.Listen, ":8098") {
		t.Fatal("incorrect network defaults", err)
	}
}

func TestInvalidPolicy(t *testing.T) {
	for field, invalidate := range map[string]func(*settings){
		"hold":      func(c *settings) { c.HoldMinutes = 0 },
		"successes": func(c *settings) { c.Required = 11 },
		"timeout":   func(c *settings) { c.TimeoutMS = 999 },
		"fallback":  func(c *settings) { c.FallbackSeconds = -5 },
		"recheck":   func(c *settings) { c.RecheckMinutes = 61 },
	} {
		cfg := testSettings()
		invalidate(&cfg)
		if _, err := loadSettings(strings.NewReader(optionsLine(t, cfg))); err == nil {
			t.Error("accepted invalid", field)
		}
	}
}

func TestInvalidSettings(t *testing.T) {
	line := optionsLine(t, testSettings())
	for _, raw := range []string{
		"", "null\n", "{}\n", strings.TrimSpace(line), strings.TrimSpace(line) + " {}\n",
		strings.Repeat(" ", 32<<10) + line, "{\"proxy\":\"sensitive\n",
		"{\"metadata_proxy\":\"sensitive\"," + line[1:],
	} {
		if _, err := loadSettings(strings.NewReader(raw)); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("invalid or unsafe option handling")
		}
	}
	for _, addr := range []string{"ftp://sensitive@localhost:8999", "https://sensitive@localhost:65536", "http://sensitive:invalid", "http://localhost/sensitive"} {
		if _, err := (settings{Proxy: addr}).proxyURL(); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("invalid or unsafe proxy handling")
		}
	}
	for _, cfg := range []settings{
		{Listen: "0.0.0.0:8098"}, {Listen: "127.0.0.1:0"}, {Listen: "192.168.1.1:8098", Allow: "192.0.0.0/8"},
		{Listen: "192.168.1.1:8098", Allow: "10.0.0.0/8"}, {Listen: "172.16.0.1:8098", Allow: "172.0.0.0/8"},
	} {
		if _, err := cfg.subnet(); err == nil {
			t.Error("unsafe monitor subnet accepted", cfg.Listen, cfg.Allow)
		}
	}
}
