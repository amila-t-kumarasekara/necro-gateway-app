// Package policy enforces SSRF protection, read-only mode, rate limits and
// bounded HTTP access for everything the gateway sends to legacy hosts.
package policy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MaxBody is the per-response byte cap.
const MaxBody = 10 << 20

// Guard holds the network policy.
type Guard struct {
	// AllowPrivate disables the private-range block (local/demo only).
	AllowPrivate bool
	// AllowHosts are hostnames that bypass the private-range block.
	AllowHosts []string
	// OnlyAllowHosts, when non-empty, restricts registration to these hosts
	// (used by the public demo instance).
	OnlyAllowHosts []string

	mu      sync.Mutex
	buckets map[string]*bucket
	// RateLimit is calls per minute per key+tool (0 = unlimited).
	RateLimit int
}

type bucket struct {
	start time.Time
	n     int
}

// ErrBlocked is returned when a request is rejected by policy.
var ErrBlocked = errors.New("blocked by network policy")

func (g *Guard) hostAllowed(host string) bool {
	host = strings.ToLower(host)
	for _, h := range g.AllowHosts {
		if strings.EqualFold(strings.TrimSpace(h), host) {
			return true
		}
	}
	return false
}

// CheckURL validates scheme and host allowlists (IP ranges are enforced at
// dial time so that DNS rebinding and redirects are covered).
func (g *Guard) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid URL", ErrBlocked)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q not allowed", ErrBlocked, u.Scheme)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if len(g.OnlyAllowHosts) > 0 {
		ok := false
		for _, h := range g.OnlyAllowHosts {
			if strings.EqualFold(h, u.Hostname()) {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("%w: host %q is not on this instance's allowlist", ErrBlocked, u.Hostname())
		}
	}
	return nil
}

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.ParseIP("169.254.169.254"))
}

// Client returns an http.Client whose dialer rejects private addresses unless
// permitted, and which re-validates every redirect.
func (g *Guard) Client(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	d.Control = func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("%w: unresolved address", ErrBlocked)
		}
		if privateIP(ip) && !g.AllowPrivate {
			// allow-listed hostnames are checked by name in the transport below
			return fmt.Errorf("%w: %s is a private address (set NECRO_ALLOW_PRIVATE=true for local use)", ErrBlocked, ip)
		}
		return nil
	}
	dialAllowed := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			if g.hostAllowed(host) {
				return dialAllowed.DialContext(ctx, network, addr)
			}
			return d.DialContext(ctx, network, addr)
		},
		MaxIdleConns: 50, IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return g.CheckURL(req.URL.String())
		},
	}
}

// HTTP wraps a guarded client with bounded GET/POST helpers.
type HTTP struct {
	G *Guard
	C *http.Client
}

// NewHTTP builds a bounded client.
func (g *Guard) NewHTTP(timeout time.Duration) *HTTP { return &HTTP{G: g, C: g.Client(timeout)} }

// Get performs a bounded GET.
func (h *HTTP) Get(ctx context.Context, u string) ([]byte, int, error) {
	if err := h.G.CheckURL(u); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "text/xml, application/xml, application/wsdl+xml, */*")
	req.Header.Set("User-Agent", "necro-gateway/0.1")
	return h.do(req)
}

// Post performs a bounded POST.
func (h *HTTP) Post(ctx context.Context, u, contentType string, body []byte, headers map[string]string) ([]byte, int, error) {
	if err := h.G.CheckURL(u); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(string(body)))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "necro-gateway/0.1")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return h.do(req)
}

func (h *HTTP) do(req *http.Request) ([]byte, int, error) {
	resp, err := h.C.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(b) > MaxBody {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes", MaxBody)
	}
	return b, resp.StatusCode, nil
}

// Allow implements a fixed-window rate limiter keyed by caller+tool.
func (g *Guard) Allow(key string) bool {
	if g.RateLimit <= 0 {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.buckets == nil {
		g.buckets = map[string]*bucket{}
	}
	now := time.Now()
	b := g.buckets[key]
	if b == nil || now.Sub(b.start) >= time.Minute {
		g.buckets[key] = &bucket{start: now, n: 1}
		return true
	}
	if b.n >= g.RateLimit {
		return false
	}
	b.n++
	return true
}
