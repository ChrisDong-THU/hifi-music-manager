package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"hifi.local/network-guard/internal/bandwidth"
)

//go:embed web/index.html
var dashboard []byte

//go:embed web/favicon.svg
var favicon []byte

type link struct {
	url     string
	expires time.Time
}

type server struct {
	metadata                *metadataRelay
	tidalDisabled           bool
	upstream                *upstream
	secret, local, protocol string
	hooks                   bandwidth.Hooks
	subnet                  netip.Prefix
	mu                      sync.Mutex
	links                   map[string]link
}

func (s *server) expireLinks(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, item := range s.links {
		if !now.Before(item.expires) {
			delete(s.links, key)
		}
	}
}

func token() string {
	var buf [24]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func (s *server) monitor(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	addr, err := netip.ParseAddr(host)
	if err != nil || !s.subnet.Contains(addr) || r.Method != "GET" {
		http.Error(w, "Forbidden", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	switch r.URL.Path {
	case "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(dashboard)
	case "/favicon.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(favicon)
	case "/api/status":
		state := s.upstream.route.snapshot()
		state.Protocol = s.protocol
		state.Hooks = s.hooks
		state.TidalDisabled = s.tidalDisabled
		state.Metadata = s.metadata.status()
		state.Ready = s.tidalDisabled || s.hooks.Dash && s.hooks.File
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(state)
	default:
		http.NotFound(w, r)
	}
}

func fail(w http.ResponseWriter, err error) {
	var status statusError
	switch {
	case errors.Is(err, errNative):
		w.WriteHeader(409)
	case errors.As(err, &status):
		w.WriteHeader(int(status))
	default:
		w.WriteHeader(http.StatusBadGateway)
	}
}

func (s *server) localAPI() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /file/{key}", s.file)
	m.HandleFunc("POST /{operation}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+s.secret {
			w.WriteHeader(403)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
		raw := string(data)
		if err != nil || !validCDN(raw) {
			w.WriteHeader(409)
			return
		}
		switch r.PathValue("operation") {
		case "segment", "init":
			b, err := s.upstream.get(r.Context(), raw, nil, r.PathValue("operation") != "init")
			if err != nil {
				fail(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(b.data)
		case "register":
			now := time.Now()
			key := token()
			s.mu.Lock()
			if len(s.links) >= 256 {
				s.mu.Unlock()
				w.WriteHeader(409)
				return
			}
			s.links[key] = link{raw, now.Add(6 * time.Hour)}
			s.mu.Unlock()
			io.WriteString(w, s.local+"/file/"+key)
		default:
			http.NotFound(w, r)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect && s.metadata != nil {
			s.metadata.ServeHTTP(w, r)
			return
		}
		if s.tidalDisabled {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		m.ServeHTTP(w, r)
	})
}

func parseSpan(header string) (int64, int64, error) {
	if header == "" {
		return 0, 1 << 62, nil
	}
	a, b, ok := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
	start, err := strconv.ParseInt(a, 10, 63)
	if !strings.HasPrefix(header, "bytes=") || !ok || err != nil || start < 0 {
		return 0, 0, errors.New("invalid range")
	}
	if b == "" {
		return start, 1 << 62, nil
	}
	end, err := strconv.ParseInt(b, 10, 63)
	if err != nil || end < start {
		return 0, 0, errors.New("invalid range")
	}
	return start, end, nil
}

func (s *server) file(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	item, ok := s.links[r.PathValue("key")]
	s.mu.Unlock()
	if !ok || !time.Now().Before(item.expires) {
		w.WriteHeader(410)
		return
	}
	start, last, err := parseSpan(r.Header.Get("Range"))
	if err != nil {
		w.WriteHeader(416)
		return
	}
	head := r.Method == http.MethodHead
	var total int64
	for start <= last {
		end := min(start+blockSize-1, last)
		// A single byte gives the actual file size even on signed GET-only URLs.
		if head {
			end = start
		}
		b, err := s.upstream.get(r.Context(), item.url, &span{start, end}, !head)
		if err != nil {
			if total != 0 {
				panic(http.ErrAbortHandler)
			}
			if errors.Is(err, errNative) {
				// Only the loopback capability holder can follow the provider's own URL.
				w.Header().Set("Location", item.url)
				w.WriteHeader(http.StatusTemporaryRedirect)
			} else {
				fail(w, err)
			}
			return
		}
		if total == 0 {
			total = b.total
			last = min(last, total-1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Length", strconv.FormatInt(last-start+1, 10))
			w.Header().Set("Content-Type", b.mime)
			if r.Header.Get("Range") != "" {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, last, total))
				w.WriteHeader(206)
			}
			if head {
				return
			}
		} else if total != b.total {
			panic(http.ErrAbortHandler)
		}
		if _, err = w.Write(b.data); err != nil {
			return
		}
		start += int64(len(b.data))
	}
}
