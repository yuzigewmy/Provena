package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const LLMProxyPathPrefix = "/internal/llm-proxy/"

// ProxyTarget holds the real upstream provider credentials in Go host memory.
// Credentials never enter subprocess environment variables or transient sandbox files.
type ProxyTarget struct {
	RunID           string
	ProviderKind    string // "anthropic" | "openai"
	UpstreamBaseURL string
	APIKey          string
	ExtraHeaders    map[string]string
	MaxRequests     int
	OnDispatch      func(context.Context) error
}

// ProxyLease is the short-lived handle issued to one CLI run.
type ProxyLease struct {
	Token      string
	AuthSecret string // "ephemeral_<token>" placed into transient sandbox config
	BaseURL    string // e.g. "http://127.0.0.1:<port>/internal/llm-proxy/<token>"
	Revoke     func()
}

type activeProxyEntry struct {
	target   ProxyTarget
	upstream *url.URL
	secret   string
	requests atomic.Int64
	revoked  atomic.Bool
}

// CredentialProxy is the zero-secret local loopback reverse proxy (inspired by AI-Scientist-v3).
// It keeps real API keys strictly inside the Go host process while giving sandboxed CLI
// subprocesses a short-lived loopback URL and ephemeral token.
type CredentialProxy struct {
	mu          sync.RWMutex
	entries     map[string]*activeProxyEntry
	baseOrigin  string // e.g. "http://127.0.0.1:8080"
	transport   http.RoundTripper
	standalone  *http.Server
	standaloneL net.Listener
}

// NewCredentialProxy constructs a loopback credential proxy.
// If baseOrigin is empty, call StartStandalone() to bind an ephemeral 127.0.0.1:0 listener.
func NewCredentialProxy(baseOrigin string) *CredentialProxy {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.ResponseHeaderTimeout = 120 * time.Second
	transport.IdleConnTimeout = 90 * time.Second
	return &CredentialProxy{
		entries:    make(map[string]*activeProxyEntry),
		baseOrigin: strings.TrimRight(strings.TrimSpace(baseOrigin), "/"),
		transport:  transport,
	}
}

// SetBaseOrigin updates the loopback origin used to build lease URLs (e.g. "http://127.0.0.1:8080").
func (p *CredentialProxy) SetBaseOrigin(origin string) {
	p.mu.Lock()
	p.baseOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
	p.mu.Unlock()
}

// StartStandalone binds an internal 127.0.0.1:0 HTTP server for the proxy (useful in tests
// or when running without sharing the main workbench HTTP listener).
func (p *CredentialProxy) StartStandalone() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.standaloneL != nil {
		return p.baseOrigin, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
	}
	p.standaloneL = ln
	p.standalone = srv
	p.baseOrigin = "http://" + ln.Addr().String()
	go func() {
		_ = srv.Serve(ln)
	}()
	return p.baseOrigin, nil
}

// Close shuts down the standalone listener (if started) and revokes all active tokens.
func (p *CredentialProxy) Close() error {
	p.mu.Lock()
	for k, entry := range p.entries {
		entry.revoked.Store(true)
		delete(p.entries, k)
	}
	srv := p.standalone
	p.standalone = nil
	p.standaloneL = nil
	p.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
	return nil
}

// RegisterRun allocates an ephemeral loopback proxy lease for a single CLI task.
func (p *CredentialProxy) RegisterRun(target ProxyTarget) (ProxyLease, error) {
	parsed, err := url.Parse(strings.TrimSpace(target.UpstreamBaseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ProxyLease{}, fmt.Errorf("invalid upstream proxy base URL %q", target.UpstreamBaseURL)
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ProxyLease{}, err
	}
	token := hex.EncodeToString(raw[:])
	secret := "ephemeral_" + token

	p.mu.Lock()
	origin := p.baseOrigin
	if origin == "" {
		p.mu.Unlock()
		return ProxyLease{}, errors.New("credential proxy loopback origin is not initialized")
	}
	entry := &activeProxyEntry{
		target:   target,
		upstream: parsed,
		secret:   secret,
	}
	p.entries[token] = entry
	p.mu.Unlock()

	var revokeOnce sync.Once
	revoke := func() {
		revokeOnce.Do(func() {
			entry.revoked.Store(true)
			p.mu.Lock()
			delete(p.entries, token)
			p.mu.Unlock()
		})
	}
	return ProxyLease{
		Token:      token,
		AuthSecret: secret,
		BaseURL:    origin + LLMProxyPathPrefix + token,
		Revoke:     revoke,
	}, nil
}

// ServeHTTP handles /internal/llm-proxy/{runToken}/{rest...} strictly over loopback.
func (p *CredentialProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "loopback access only", http.StatusForbidden)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, LLMProxyPathPrefix)
	if !ok || rest == "" {
		http.NotFound(w, r)
		return
	}
	token, subpath, _ := strings.Cut(rest, "/")
	if token == "" {
		http.Error(w, "missing proxy token", http.StatusUnauthorized)
		return
	}

	p.mu.RLock()
	entry := p.entries[token]
	p.mu.RUnlock()
	if entry == nil || entry.revoked.Load() {
		http.Error(w, "invalid or revoked run token", http.StatusUnauthorized)
		return
	}

	// Verify caller presented the matching ephemeral secret (if auth header sent).
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		presented := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if presented != entry.secret && presented != token {
			http.Error(w, "ephemeral authorization mismatch", http.StatusUnauthorized)
			return
		}
	}
	if xKey := strings.TrimSpace(r.Header.Get("x-api-key")); xKey != "" {
		if xKey != entry.secret && xKey != token {
			http.Error(w, "ephemeral api key mismatch", http.StatusUnauthorized)
			return
		}
	}

	count := entry.requests.Add(1)
	if entry.target.MaxRequests > 0 && int(count) > entry.target.MaxRequests {
		http.Error(w, "single-run proxy request budget exceeded", http.StatusTooManyRequests)
		return
	}
	if entry.target.OnDispatch != nil {
		if err := entry.target.OnDispatch(r.Context()); err != nil {
			http.Error(w, "project model run budget exceeded", http.StatusTooManyRequests)
			return
		}
	}

	upstreamPath := joinProxyPath(entry.upstream.Path, subpath)
	rp := &httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1, // Immediate flush for SSE/streaming deltas
		Director: func(req *http.Request) {
			req.URL.Scheme = entry.upstream.Scheme
			req.URL.Host = entry.upstream.Host
			req.URL.Path = upstreamPath
			req.URL.RawPath = ""
			req.URL.RawQuery = r.URL.RawQuery
			req.Host = entry.upstream.Host

			// Strip ephemeral sandbox tokens before forwarding upstream.
			req.Header.Del("Authorization")
			req.Header.Del("x-api-key")

			if key := strings.TrimSpace(entry.target.APIKey); key != "" {
				if strings.EqualFold(entry.target.ProviderKind, "anthropic") {
					req.Header.Set("x-api-key", key)
					req.Header.Set("Authorization", "Bearer "+key)
				} else {
					req.Header.Set("Authorization", "Bearer "+key)
				}
			}
			for hk, hv := range entry.target.ExtraHeaders {
				if strings.TrimSpace(hk) != "" {
					req.Header.Set(hk, hv)
				}
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			// Sanitized error: never leak upstream credentials or raw host internals.
			http.Error(rw, "upstream provider request failed", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

// joinProxyPath joins basePath and request subpath while avoiding duplicate /v1/v1 prefixes.
func joinProxyPath(basePath, subpath string) string {
	base := strings.TrimRight(basePath, "/")
	sub := strings.TrimLeft(subpath, "/")
	if sub == "" {
		if base == "" {
			return "/"
		}
		return base
	}
	if strings.HasSuffix(base, "/v1") && (sub == "v1" || strings.HasPrefix(sub, "v1/")) {
		sub = strings.TrimLeft(strings.TrimPrefix(sub, "v1"), "/")
		if sub == "" {
			return base
		}
	}
	if base == "" {
		return "/" + sub
	}
	return base + "/" + sub
}

func isLoopbackRemote(remoteAddr string) bool {
	if remoteAddr == "" {
		// Direct ServeHTTP calls in unit tests using httptest.NewRequest have RemoteAddr = "192.0.2.1:1234" or "".
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return strings.EqualFold(host, "localhost")
	}
	// Allow httptest default RFC5737 test IP 192.0.2.1 only when used without real network?
	// No: real loopback check strictly allows loopback IPs.
	return ip.IsLoopback()
}
