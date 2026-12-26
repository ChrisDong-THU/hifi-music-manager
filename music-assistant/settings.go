package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type settings struct {
	Listen          string `json:"listen"`
	Allow           string `json:"allow"`
	Proxy           string `json:"proxy"`
	HoldMinutes     int    `json:"hold_minutes"`
	RecheckMinutes  int    `json:"recheck_minutes"`
	Required        int    `json:"required_successes"`
	FallbackSeconds int    `json:"fallback_seconds"`
	TimeoutMS       int    `json:"timeout_ms"`
}

func defaults() settings {
	return settings{Proxy: "http://127.0.0.1:7890", HoldMinutes: 30, RecheckMinutes: 5,
		Required: 3, FallbackSeconds: 30, TimeoutMS: 5500}
}

type policy struct {
	hold, recheck, fallback, timeout time.Duration
	required                         int
}

func (c settings) policy() policy {
	return policy{
		hold:     time.Duration(c.HoldMinutes) * time.Minute,
		recheck:  time.Duration(c.RecheckMinutes) * time.Minute,
		fallback: time.Duration(c.FallbackSeconds) * time.Second,
		timeout:  time.Duration(c.TimeoutMS) * time.Millisecond,
		required: c.Required,
	}
}

// Absent fields inherit the file, then the built-in defaults. Never include
// input values in errors: the proxy URL may contain credentials.
func loadSettings(root string, options io.Reader) (settings, error) {
	cfg := defaults()
	raw, err := os.ReadFile(filepath.Join(root, "tidal_guard.json"))
	if err == nil {
		if json.Unmarshal(raw, &cfg) != nil {
			return settings{}, errors.New("invalid tidal_guard.json")
		}
	} else if !os.IsNotExist(err) {
		return settings{}, err
	}
	if options != nil {
		decoder := json.NewDecoder(io.LimitReader(options, 32<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&cfg) != nil {
			return settings{}, errors.New("invalid worker options")
		}
	}
	if cfg.HoldMinutes < 1 || cfg.HoldMinutes > 1440 || cfg.RecheckMinutes < 1 || cfg.RecheckMinutes > 60 ||
		cfg.Required < 1 || cfg.Required > 10 || cfg.FallbackSeconds < 1 || cfg.FallbackSeconds > 300 ||
		cfg.TimeoutMS < 1000 || cfg.TimeoutMS > 15000 {
		return settings{}, errors.New("invalid failover policy")
	}
	if cfg.Listen == "" {
		cfg.Listen = net.JoinHostPort(localIP(), "8098")
	}
	return cfg, nil
}

func (c settings) proxyURL() (*url.URL, error) {
	p, err := url.Parse(c.Proxy)
	if err != nil || p.Hostname() == "" || (p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5") ||
		p.RawQuery != "" || p.Fragment != "" || (p.Path != "" && p.Path != "/") {
		return nil, errors.New("invalid proxy configuration")
	}
	if p.Port() != "" {
		if port, err := net.LookupPort("tcp", p.Port()); err != nil || port == 0 {
			return nil, errors.New("invalid proxy port")
		}
	}
	return p, nil
}

func (c settings) subnet() (netip.Prefix, error) {
	addr, err := netip.ParseAddrPort(c.Listen)
	if err != nil || addr.Port() == 0 || !addr.Addr().Is4() || (!addr.Addr().IsPrivate() && !addr.Addr().IsLoopback()) {
		return netip.Prefix{}, errors.New("monitor requires a private IPv4 address and port")
	}
	if c.Allow == "" {
		return netip.PrefixFrom(addr.Addr(), 24).Masked(), nil
	}
	subnet, err := netip.ParsePrefix(c.Allow)
	if err != nil || !subnet.Contains(addr.Addr()) {
		return netip.Prefix{}, errors.New("invalid LAN subnet")
	}
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8"} {
		private := netip.MustParsePrefix(cidr)
		if private.Contains(addr.Addr()) && subnet.Bits() >= private.Bits() {
			return subnet.Masked(), nil
		}
	}
	return netip.Prefix{}, errors.New("LAN subnet too broad")
}
