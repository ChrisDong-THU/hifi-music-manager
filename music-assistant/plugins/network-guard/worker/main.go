package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

// These filenames identify existing checkpoints in MA's persistent data volume.
const (
	stateFile = "tidal_guard_state.json"
	usageFile = "tidal_guard_usage.json"
)

func localIP() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return "127.0.0.1"
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func run() error {
	root := flag.String("data", "/data", "Music Assistant storage")
	dash := flag.Bool("dash", false, "DASH adapter available")
	file := flag.Bool("file", false, "file adapter available")
	flag.Parse()
	cfg, err := loadSettings(os.Stdin)
	if err != nil {
		return err
	}
	hooks := bandwidth.Hooks{Dash: *dash, File: *file}
	return serve(*root, cfg, hooks)
}

func serve(root string, cfg settings, hooks bandwidth.Hooks) error {
	p, err := cfg.proxyURL()
	if err != nil {
		return err
	}
	subnet, err := cfg.subnet()
	if err != nil {
		return err
	}
	monitor, err := net.Listen("tcp4", cfg.Listen)
	if err != nil {
		return err
	}
	defer monitor.Close()
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer local.Close()
	r := newRoute(filepath.Join(root, stateFile), time.Now, cfg.policy())
	s := &server{
		upstream:      newUpstream(r, p),
		metadata:      newMetadata(cfg, p),
		tidalDisabled: !cfg.TidalEnabled,
		local:         "http://" + local.Addr().String(),
		secret:        token(),
		protocol:      p.Scheme,
		subnet:        subnet,
		links:         make(map[string]link),
		hooks:         hooks,
	}
	if cfg.TidalEnabled && (!hooks.Dash || !hooks.File) {
		fmt.Fprintln(os.Stderr, "Network Guard: 接口兼容性受限，未接入的请求保留原生播放")
	}
	done := make(chan error, 3)
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); done <- nil }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(signals)
	defer r.saveUsage()
	go func() { done <- serveHTTP(local, s.localAPI()) }()
	go func() { done <- serveHTTP(monitor, http.HandlerFunc(s.monitor)) }()
	if err := s.handshake(os.Stdout, monitor.Addr().String(), cfg.TimeoutMS); err != nil {
		return err
	}
	checkpoint := time.NewTicker(30 * time.Second)
	defer checkpoint.Stop()
	for {
		select {
		case err = <-done:
			return err
		case <-signals:
			return nil
		case now := <-checkpoint.C:
			s.expireLinks(now)
			r.saveUsage()
		}
	}
}

func serveHTTP(listener net.Listener, handler http.Handler) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    16384,
	}
	return srv.Serve(listener)
}

func (s *server) handshake(out io.Writer, monitor string, timeoutMS int) error {
	// Handshake stays on the private stdout pipe. Close stdin to stop the worker.
	hello := map[string]any{
		"url": s.local, "token": s.secret, "monitor": monitor,
		"timeout_ms": maxAttempts*timeoutMS + 1500,
	}
	if s.metadata != nil {
		hello["metadata_domains"] = s.metadata.domains
		hello["metadata_token"] = s.metadata.secret
	}
	return json.NewEncoder(out).Encode(hello)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Network Guard:", err)
		os.Exit(1)
	}
}
