package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestMetadataPolicy(t *testing.T) {
	cfg := testSettings()
	cfg.Proxy = "socks5://127.0.0.1:7891"
	shared, err := cfg.proxyURL()
	if err != nil {
		t.Fatal(err)
	}
	m := newMetadata(cfg, shared)
	if m.upstream != shared || m.status().Protocol != "socks5" {
		t.Fatal("metadata did not use the shared proxy")
	}
	for _, target := range []string{"www.wikidata.org:443", "zh.wikipedia.org:443", "coverartarchive.org:443", "ia800000.us.archive.org:443"} {
		if !m.allowed(target) {
			t.Error(target)
		}
	}
	for _, target := range []string{"nano.local:443", "p3.music.126.net:443", "audio.tidal.com:443", "wikipedia.org.example.com:443", "xwikipedia.org:443", "wikipedia.org:80", "a@b.wikipedia.org:443", "127.0.0.1:443", ".wiki.archive.org:443"} {
		if m.allowed(target) {
			t.Error(target)
		}
	}
	cfg.ArchiveEnabled = false
	m = newMetadata(cfg, shared)
	if m.allowed("archive.org:443") || !m.allowed("zh.wikipedia.org:443") {
		t.Fatal("independent metadata settings ignored")
	}
	cfg.MetadataEnabled = false
	m = newMetadata(cfg, shared)
	if m.status().Enabled {
		t.Fatal("metadata still enabled")
	}
}

func TestMetadataTunnel(t *testing.T) {
	// Echo a synthetic payload on an HTTP CONNECT tunnel, without contacting an origin.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "zh.wikipedia.org:443" || r.Header.Get("Proxy-Authorization") != "Basic dTpw" || r.Header.Get("Authorization") != "" {
			t.Error("wrong target or credentials forwarded")
			w.WriteHeader(403)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		io.Copy(conn, rw.Reader)
	}))
	defer upstream.Close()
	p, _ := url.Parse(upstream.URL)
	p.User = url.UserPassword("u", "p")
	m := newMetadata(testSettings(), p)
	s := &server{metadata: m, tidalDisabled: true}
	worker := httptest.NewServer(s.localAPI())
	defer worker.Close()
	dial := func(secret string, code int) (net.Conn, *bufio.Reader) {
		t.Helper()
		c, err := net.DialTimeout("tcp", worker.Listener.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(c, "CONNECT zh.wikipedia.org:443 HTTP/1.1\r\nHost: zh.wikipedia.org:443\r\nProxy-Authorization: Bearer %s\r\nAuthorization: private\r\n\r\n", secret)
		reader := bufio.NewReader(c)
		response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
		if err != nil || response.StatusCode != code {
			t.Fatalf("expected HTTP %d, got %v / %v", code, response, err)
		}
		return c, reader
	}
	dial("wrong", 403)
	c, reader := dial(m.secret, 200)
	io.WriteString(c, "synthetic\n")
	if line, err := reader.ReadString('\n'); err != nil || line != "synthetic\n" {
		t.Fatal(err, line)
	}
	c.Close()
	upstream.Close()
	dial(m.secret, 502)
	if status := m.status(); status.Opened != 1 || status.Failed != 1 {
		t.Fatal(status)
	}
}
