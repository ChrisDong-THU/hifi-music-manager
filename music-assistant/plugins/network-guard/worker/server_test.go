package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTLSOverConnect(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "s=a%2Bb" || r.Header.Get("Authorization") != "" {
			t.Error("request changed")
		}
		fmt.Fprint(w, "synthetic")
	}))
	defer origin.Close()
	addr := origin.Listener.Addr().String()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != addr {
			w.WriteHeader(403)
			return
		}
		up, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer up.Close()
		down, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer down.Close()
		io.WriteString(down, "HTTP/1.1 200 OK\r\n\r\n")
		go io.Copy(up, down)
		io.Copy(down, up)
	}))
	defer relay.Close()
	p, _ := url.Parse(relay.URL)
	u := newUpstream(testRoute("", time.Now), p)
	defer u.clients[proxy].CloseIdleConnections()
	u.clients[proxy].Transport.(*http.Transport).TLSClientConfig = origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	u.clients[direct].Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrUnexpectedEOF }
	b, err := u.get(t.Context(), origin.URL+"/part?s=a%2Bb", nil, true)
	if err != nil || string(b.data) != "synthetic" || u.route.total[proxy] != 9 {
		t.Fatal(err, b, u.route.total)
	}
}

func pair(t *testing.T, origin, relay http.HandlerFunc) (*upstream, string) {
	t.Helper()
	a, b := httptest.NewServer(origin), httptest.NewServer(relay)
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	p, _ := url.Parse(b.URL)
	return newUpstream(testRoute("", time.Now), p), a.URL + "/part?sig=a%2Fb%3D&x=1"
}

func TestTruncatedSegment(t *testing.T) {
	u, raw := pair(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "bad")
	}, func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.URL.RawQuery != "sig=a%2Fb%3D&x=1" {
			t.Error("lost signed query")
		}
		fmt.Fprint(w, "complete")
	})
	b, err := u.get(t.Context(), raw, nil, true)
	if err != nil || string(b.data) != "complete" || u.route.total != [2]int64{3, 8} {
		t.Fatal(err, b, u.route.total)
	}
	data, _ := json.Marshal(u.route.snapshot())
	if bytes.Contains(data, []byte("sig=")) {
		t.Fatal("leaked signature")
	}
}

func TestStatus(t *testing.T) {
	for _, code := range []int{401, 403, 404, 429, 408, 503} {
		u, raw := pair(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) },
			func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
		b, err := u.get(t.Context(), raw, nil, true)
		if code == 408 || code == 503 {
			if err != nil || string(b.data) != "ok" || u.route.until.IsZero() {
				t.Error(code, err)
			}
		} else if !errors.Is(err, statusError(code)) || !u.route.until.IsZero() {
			t.Error(code, err)
		}
	}
}

func TestSeekAndRetrySameBlock(t *testing.T) {
	data := make([]byte, 2*blockSize+425)
	for i := range data {
		data[i] = byte(i % 251)
	}
	serve := func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "blob", time.Time{}, bytes.NewReader(data))
	}
	u, raw := pair(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Range"), "bytes=17-") {
			serve(w, r)
			return
		}
		w.WriteHeader(502)
	}, serve)
	s := &server{upstream: u, links: map[string]link{"test": {raw, time.Now().Add(time.Minute)}}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/file/test", nil)
	req.Header.Set("Range", "bytes=17-")
	s.localAPI().ServeHTTP(w, req)
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[17:]) || u.route.total[proxy] != int64(len(data))-17-blockSize {
		t.Fatal(w.Code, w.Body.Len(), u.route.total)
	}
}

func TestMonitorAndCapabilities(t *testing.T) {
	s := &server{secret: "private", subnet: netip.MustParsePrefix("192.168.1.0/24"), links: map[string]link{}, upstream: &upstream{route: testRoute("", time.Now)}}
	for _, tc := range []struct {
		method, path, addr string
		code               int
	}{
		{"GET", "/api/status", "192.168.1.5:80", 200}, {"POST", "/register", "192.168.1.5:80", 403},
		{"GET", "/file/test", "192.168.1.5:80", 404}, {"GET", "/", "192.168.2.1:80", 403},
		{"GET", "/favicon.svg", "192.168.1.5:80", 200}, {"GET", "/favicon.svg", "192.168.2.1:80", 403},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = tc.addr
		s.monitor(w, req)
		if w.Code != tc.code || strings.Contains(w.Body.String(), s.secret) {
			t.Fatal(tc, w.Code)
		}
	}
	for _, tc := range []struct {
		raw, auth string
		code      int
	}{
		{"https://audio.tidal.com/foo", "", 403}, {"https://audio.tidal.com/foo", "Bearer private", 200},
		{"http://127.0.0.1", "Bearer private", 409}, {"https://audio.tidal.com.example.org", "Bearer private", 409},
		{"https://a.tidal.com@127.0.0.1", "Bearer private", 409},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/register", strings.NewReader(tc.raw))
		req.Header.Set("Authorization", tc.auth)
		s.localAPI().ServeHTTP(w, req)
		if w.Code != tc.code || strings.Contains(w.Body.String(), tc.raw) {
			t.Fatal(tc, w.Code)
		}
	}
}

func TestHeadReadsOneByte(t *testing.T) {
	u, raw := pair(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=17-17" {
			t.Error("unnecessary traffic on HEAD")
		}
		w.Header().Set("Content-Range", "bytes 17-17/5000000")
		w.WriteHeader(206)
		w.Write([]byte{42})
	}, http.NotFound)
	s := &server{upstream: u, links: map[string]link{"test": {raw, time.Now().Add(time.Minute)}}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("HEAD", "/file/test", nil)
	req.Header.Set("Range", "bytes=17-")
	s.localAPI().ServeHTTP(w, req)
	if w.Code != 206 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "4999983" || u.route.total != [2]int64{1, 0} {
		t.Fatal(w.Code, w.Header(), u.route.total)
	}
}

func TestUnexpectedPartialSegment(t *testing.T) {
	u, raw := pair(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		fmt.Fprint(w, "partial")
	}, http.NotFound)
	if _, err := u.get(t.Context(), raw, nil, true); !errors.Is(err, errNative) {
		t.Fatalf("incomplete segment should fall back to provider, got %v", err)
	}
}

func TestContentRange(t *testing.T) {
	part := span{17, 40}
	for _, header := range []string{"bytes 16-40/44", "bytes 17-39/44", "bytes 17-40/44junk", "bytes 17-40/0", "bytes 17-40/*"} {
		if _, _, ok := part.contentRange(header); ok {
			t.Errorf("invalid range accepted %q", header)
		}
	}
	if n, total, ok := part.contentRange("bytes 17-19/20"); !ok || n != 3 || total != 20 {
		t.Fatal("valid final range rejected")
	}
}

func TestExpiredLinks(t *testing.T) {
	now := time.Now()
	s := &server{links: map[string]link{"expired": {expires: now}, "valid": {expires: now.Add(time.Hour)}}}
	w := httptest.NewRecorder()
	s.localAPI().ServeHTTP(w, httptest.NewRequest("GET", "/file/expired", nil))
	if w.Code != http.StatusGone {
		t.Fatal("expired link still accessible")
	}
	s.expireLinks(now)
	if _, ok := s.links["valid"]; !ok || len(s.links) != 1 {
		t.Fatal("incorrect expired link cleanup")
	}
}
