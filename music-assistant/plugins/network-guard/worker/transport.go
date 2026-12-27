package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const blockSize int64 = 512 << 10
const maxSegment int64 = 16 << 20

var errNative = errors.New("use native transport")

type statusError int

func (e statusError) Error() string { return "HTTP " + strconv.Itoa(int(e)) }

type upstream struct {
	route   *route
	clients [2]*http.Client
}

func newUpstream(r *route, p *url.URL) *upstream {
	u := &upstream{route: r}
	for i := range u.clients {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil
		if i == proxy {
			t.Proxy = http.ProxyURL(p)
		}
		t.DisableCompression = true
		t.IdleConnTimeout = 45 * time.Second
		t.MaxIdleConnsPerHost = 6
		u.clients[i] = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return u
}

func validCDN(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return strings.HasSuffix(h, ".tidal.com") || strings.HasSuffix(h, ".tidalhifi.com")
}

type span struct{ start, end int64 }

// A range may be shorter than requested only at the end of the file.
// Do not stitch a mismatched block into an otherwise valid stream.
func (part span) contentRange(header string) (size, total int64, ok bool) {
	bounds, length, found := strings.Cut(header, "/")
	total, err := strconv.ParseInt(length, 10, 64)
	if !found || err != nil || total <= part.start {
		return 0, 0, false
	}
	end := min(part.end, total-1)
	if bounds != fmt.Sprintf("bytes %d-%d", part.start, end) {
		return 0, 0, false
	}
	return end - part.start + 1, total, true
}

type meteredReader struct {
	body  io.Reader
	route *route
	path  int
}

func (m meteredReader) Read(buf []byte) (int, error) {
	n, err := m.body.Read(buf)
	if n > 0 {
		m.route.count(m.path, n)
	}
	return n, err
}

// Never propagate a signed URL, proxy credential or upstream error body.
func classify(err error) error {
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return errors.New("certificate validation failed")
	}
	return errNetwork
}

func (u *upstream) get(ctx context.Context, raw string, part *span, sample bool) (block, error) {
	return u.route.fetch(ctx, sample, func(ctx context.Context, path int) (block, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return block{}, errNative
		}
		if part != nil {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", part.start, part.end))
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := u.clients[path].Do(req)
		if err != nil {
			return block{}, classify(err)
		}
		defer resp.Body.Close()
		code := resp.StatusCode
		if code == 408 || code >= 500 || path == proxy && code == 407 {
			return block{}, errNetwork
		}
		if code >= 400 {
			return block{}, statusError(code)
		}
		if code >= 300 || part == nil && code != http.StatusOK {
			return block{}, errNative
		}
		limit := maxSegment
		var result block
		result.mime = resp.Header.Get("Content-Type")
		if part != nil {
			if code != 206 {
				return block{}, errNative
			}
			var ok bool
			limit, result.total, ok = part.contentRange(resp.Header.Get("Content-Range"))
			if !ok {
				return block{}, errNetwork
			}
		}
		if resp.ContentLength > limit {
			return block{}, errNative
		}
		reader := meteredReader{resp.Body, u.route, path}
		if resp.ContentLength > 0 {
			result.data = make([]byte, resp.ContentLength)
			_, err = io.ReadFull(reader, result.data)
		} else {
			result.data, err = io.ReadAll(io.LimitReader(reader, limit+1))
		}
		if err != nil {
			return block{}, classify(err)
		}
		size := int64(len(result.data))
		if size > limit {
			return block{}, errNative
		}
		if size == 0 || part != nil && size != limit {
			return block{}, errNetwork
		}
		return result, nil
	})
}
