package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	xproxy "golang.org/x/net/proxy"
	"hifi.local/network-guard/internal/bandwidth"
)

// Only the MA adapter has the ephemeral capability. The worker forwards
// encrypted bytes and never terminates the origin's TLS connection.
type metadataRelay struct {
	upstream               *url.URL
	domains                []string
	secret                 string
	active, opened, failed atomic.Int64
}

func newMetadata(cfg settings, p *url.URL) *metadataRelay {
	if !cfg.MetadataEnabled {
		return nil
	}
	domains := []string{"wikipedia.org", "wikidata.org"}
	if cfg.ArchiveEnabled {
		domains = append(domains, "coverartarchive.org", "archive.org")
	}
	return &metadataRelay{upstream: p, domains: domains, secret: token()}
}

func (m *metadataRelay) status() bandwidth.Metadata {
	if m == nil {
		return bandwidth.Metadata{}
	}
	return bandwidth.Metadata{Enabled: true, Protocol: m.upstream.Scheme, Active: m.active.Load(), Opened: m.opened.Load(), Failed: m.failed.Load()}
}

func (m *metadataRelay) allowed(target string) bool {
	host, port, err := net.SplitHostPort(target)
	if err != nil || port != "443" || target != host+":443" || len(host) > 253 {
		return false
	}
	host = strings.ToLower(host)
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	for _, domain := range m.domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func (m *metadataRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != "Bearer "+m.secret || !m.allowed(r.Host) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	up, err := dialTunnel(ctx, m.upstream, r.Host)
	if err != nil {
		m.failed.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer up.Close()
	down, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	// Hijacked connections retain the worker's request timeout on some runtimes.
	deadline := time.Now().Add(3 * time.Minute)
	down.SetDeadline(deadline)
	up.SetDeadline(deadline)
	if _, err = io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	m.opened.Add(1)
	m.active.Add(1)
	defer m.active.Add(-1)
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, rw.Reader)
		up.Close()
		close(done)
	}()
	_, _ = io.Copy(down, up)
	down.Close()
	<-done
}

func dialTunnel(ctx context.Context, p *url.URL, target string) (net.Conn, error) {
	dialer := &net.Dialer{}
	if p.Scheme == "socks5" {
		d, err := xproxy.FromURL(p, dialer)
		if err != nil {
			return nil, err
		}
		cd, ok := d.(xproxy.ContextDialer)
		if !ok {
			return nil, errors.New("unsupported SOCKS dialer")
		}
		return cd.DialContext(ctx, "tcp", target)
	}
	port := p.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[p.Scheme]
	}
	addr := net.JoinHostPort(p.Hostname(), port)
	var conn net.Conn
	var err error
	if p.Scheme == "https" {
		td := tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: p.Hostname(), MinVersion: tls.VersionTLS12}}
		conn, err = td.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: make(http.Header)}
	if p.User != nil {
		password, _ := p.User.Password()
		credentials := []byte(p.User.Username() + ":" + password)
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString(credentials))
	}
	// Never forward the local capability, MA headers or upstream error text.
	if err = req.Write(conn); err == nil {
		res, readErr := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 32<<10)), req)
		if readErr == nil && res.StatusCode == http.StatusOK {
			return conn, nil
		}
	}
	conn.Close()
	return nil, errors.New("metadata tunnel failed")
}
