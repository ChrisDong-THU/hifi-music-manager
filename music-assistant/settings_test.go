package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProviderOptions(t *testing.T) {
	root := t.TempDir()
	file := []byte(`{"listen":"192.168.0.2:8098","proxy":"http://localhost:7890"}`)
	if err := os.WriteFile(filepath.Join(root, "tidal_guard.json"), file, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSettings(root, strings.NewReader(`{
 "proxy":"socks5://localhost:9000","hold_minutes":2,"recheck_minutes":1,
 "required_successes":1,"fallback_seconds":7,"timeout_ms":1200
 }`))
	if err != nil {
		t.Fatal(err)
	}
	subnet, err := cfg.subnet()
	if err != nil || subnet.String() != "192.168.0.0/24" || cfg.Listen != "192.168.0.2:8098" {
		t.Fatal("lost file settings", err)
	}
	p, err := cfg.proxyURL()
	if err != nil || p.Scheme != "socks5" || p.Port() != "9000" {
		t.Fatal("proxy override not applied", err)
	}
	now := time.Unix(3000, 0)
	r := newRoute("", func() time.Time { return now })
	r.policy = cfg.policy()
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

func TestInvalidSettings(t *testing.T) {
	root := t.TempDir()
	for _, raw := range []string{`{"hold_minutes":0}`, `{"required_successes":11}`, `{"timeout_ms":999}`, `{"fallback_seconds":-5}`, `{"recheck_minutes":61}`, `{"typo":1}`, `{"proxy":"sensitive`} {
		if _, err := loadSettings(root, strings.NewReader(raw)); err == nil || strings.Contains(err.Error(), "sensitive") {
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
