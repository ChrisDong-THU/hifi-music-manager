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

	"hifi.local/tidal-guard/internal/bandwidth"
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
	options := flag.Bool("options", false, "read Music Assistant options from stdin")
	flag.Parse()
	var input io.Reader
	if *options {
		input = os.Stdin
	}
	cfg, err := loadSettings(*root, input)
	if err != nil {
		return err
	}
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
	r := newRoute(filepath.Join(*root, "tidal_guard_state.json"), time.Now)
	r.policy = cfg.policy()
	s := &server{upstream: newUpstream(r, p), local: "http://" + local.Addr().String(), secret: token(),
		protocol: p.Scheme, subnet: subnet, links: make(map[string]link), hooks: bandwidth.Hooks{Dash: *dash, File: *file}}
	if !*dash || !*file {
		fmt.Fprintln(os.Stderr, "Tidal Guard: 接口兼容性受限，未接入的请求保留原生播放")
	}
	done := make(chan error, 3)
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); done <- nil }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	for listener, handler := range map[net.Listener]http.Handler{local: s.localAPI(), monitor: http.HandlerFunc(s.monitor)} {
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
		go func() { done <- srv.Serve(listener) }()
	}
	// Handshake stays on the private stdout pipe. Close stdin to stop the worker.
	if err = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"url": s.local, "token": s.secret, "monitor": monitor.Addr().String(),
		"timeout_ms": maxAttempts*cfg.TimeoutMS + 1500,
	}); err != nil {
		return err
	}
	checkpoint := time.NewTicker(30 * time.Second)
	defer checkpoint.Stop()
	defer signal.Stop(signals)
	defer r.saveUsage()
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

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Tidal Guard:", err)
		os.Exit(1)
	}
}
