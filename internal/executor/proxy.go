package executor

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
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

	"research-agent/internal/ccswitch"
)

type LeaseConfig struct {
	RunID          string
	AppType        string // ccswitch.AppClaude | ccswitch.AppCodex
	UpstreamURL    string
	RealAPIKey     string
	TTL            time.Duration
	BeforeDispatch func(context.Context) error
}

type TokenLease struct {
	Token          string // Random runToken used in URL path
	EphemeralKey   string // "ephemeral_" + Token, injected into transient settings.json / auth.json
	ProxyBaseURL   string // http://127.0.0.1:<port>/internal/llm-proxy/<Token>
	RequestsServed func() int64
}

type activeLease struct {
	cfg          LeaseConfig
	targetURL    *url.URL
	ephemeralKey string
	expiresAt    time.Time
	dispatched   atomic.Int64
	hookOnce     sync.Once
	hookErr      error
}

// CredentialProxy listens exclusively on 127.0.0.1:0 so CLI subprocesses receive
// only short-lived ephemeral loopback tokens instead of plaintext upstream API keys.
type CredentialProxy struct {
	listener  net.Listener
	server    *http.Server
	transport *http.Transport
	baseAddr  string

	mu        sync.RWMutex
	closed    bool
	leases    map[string]*activeLease
	peerRules map[string]*PeerCriticSession
}

func StartCredentialProxy() (*CredentialProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind loopback credential proxy: %w", err)
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
	}
	p := &CredentialProxy{
		listener:  ln,
		transport: transport,
		baseAddr:  "http://" + ln.Addr().String(),
		leases:    make(map[string]*activeLease),
		peerRules: make(map[string]*PeerCriticSession),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/llm-proxy/", p.handleProxy)
	mux.HandleFunc("/internal/mcp/peer-critic/", p.handlePeerCriticMCP)

	p.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	go func() {
		_ = p.server.Serve(ln)
	}()
	return p, nil
}

func (p *CredentialProxy) Addr() string {
	if p == nil {
		return ""
	}
	return p.baseAddr
}

func (p *CredentialProxy) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.closed = true
	clear(p.leases)
	sessions := make([]*PeerCriticSession, 0, len(p.peerRules))
	for _, s := range p.peerRules {
		sessions = append(sessions, s)
	}
	clear(p.peerRules)
	p.mu.Unlock()

	for _, s := range sessions {
		s.cleanupSandboxOnly()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	p.transport.CloseIdleConnections()
	return err
}

func (p *CredentialProxy) IssueLease(cfg LeaseConfig) (TokenLease, error) {
	if p == nil {
		return TokenLease{}, errors.New("credential proxy is not running")
	}
	parsedUpstream, err := url.Parse(strings.TrimSpace(cfg.UpstreamURL))
	if err != nil || parsedUpstream.Scheme == "" || parsedUpstream.Host == "" {
		return TokenLease{}, fmt.Errorf("invalid upstream base URL %q", cfg.UpstreamURL)
	}
	var randomBytes [24]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return TokenLease{}, err
	}
	token := hex.EncodeToString(randomBytes[:])
	ephemeralKey := "ephemeral_" + token
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 45 * time.Minute
	}

	entry := &activeLease{
		cfg:          cfg,
		targetURL:    parsedUpstream,
		ephemeralKey: ephemeralKey,
		expiresAt:    time.Now().Add(ttl),
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return TokenLease{}, errors.New("credential proxy is closed")
	}
	p.leases[token] = entry
	p.mu.Unlock()

	return TokenLease{
		Token:        token,
		EphemeralKey: ephemeralKey,
		ProxyBaseURL: p.baseAddr + "/internal/llm-proxy/" + token,
		RequestsServed: func() int64 {
			return entry.dispatched.Load()
		},
	}, nil
}

func (p *CredentialProxy) Revoke(token string) {
	if p == nil || token == "" {
		return
	}
	p.mu.Lock()
	delete(p.leases, token)
	p.mu.Unlock()
}

func (p *CredentialProxy) handleProxy(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		http.Error(w, "loopback access only", http.StatusForbidden)
		return
	}

	const prefix = "/internal/llm-proxy/"
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	token, forwardPath, _ := strings.Cut(rest, "/")
	if token == "" {
		http.Error(w, "missing run token", http.StatusUnauthorized)
		return
	}

	p.mu.RLock()
	lease := p.leases[token]
	closed := p.closed
	p.mu.RUnlock()

	if closed || lease == nil || time.Now().After(lease.expiresAt) {
		http.Error(w, "run token expired or revoked", http.StatusUnauthorized)
		return
	}
	if !verifyEphemeralHeader(r, lease.ephemeralKey) {
		http.Error(w, "invalid ephemeral credential", http.StatusUnauthorized)
		return
	}

	if lease.cfg.BeforeDispatch != nil {
		lease.hookOnce.Do(func() {
			lease.hookErr = lease.cfg.BeforeDispatch(r.Context())
		})
		if lease.hookErr != nil {
			http.Error(w, lease.hookErr.Error(), http.StatusTooManyRequests)
			return
		}
	}
	lease.dispatched.Add(1)

	rp := &httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1, // Immediate chunk flushing for SSE token streams
		Rewrite: func(pr *httputil.ProxyRequest) {
			target := lease.targetURL
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.Host = target.Host
			pr.Out.URL.Path = joinUpstreamPath(target.Path, "/"+forwardPath)
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery

			// Strip ephemeral tokens and any proxy forwarding headers before injecting real upstream key.
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-Api-Key")
			pr.Out.Header.Del("X-Forwarded-For")
			pr.Out.Header.Del("Forwarded")

			if realKey := lease.cfg.RealAPIKey; realKey != "" {
				if lease.cfg.AppType == ccswitch.AppClaude {
					pr.Out.Header.Set("x-api-key", realKey)
					pr.Out.Header.Set("Authorization", "Bearer "+realKey)
				} else {
					pr.Out.Header.Set("Authorization", "Bearer "+realKey)
				}
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
			if errors.Is(req.Context().Err(), context.Canceled) {
				return
			}
			http.Error(rw, "upstream model gateway unreachable", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

func verifyEphemeralHeader(r *http.Request, want string) bool {
	if xKey := strings.TrimSpace(r.Header.Get("x-api-key")); xKey != "" {
		if subtle.ConstantTimeCompare([]byte(xKey), []byte(want)) == 1 {
			return true
		}
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if bearer, ok := strings.CutPrefix(auth, "Bearer "); ok {
			if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(bearer)), []byte(want)) == 1 {
				return true
			}
		}
	}
	return false
}

// joinUpstreamPath cleanly joins upstream base path (e.g. "/v1" or "/api/anthropic")
// with incoming CLI request path (e.g. "/v1/messages" or "/v1/responses") without
// producing duplicate "/v1/v1/..." segments.
func joinUpstreamPath(basePath, reqPath string) string {
	base := strings.TrimRight(basePath, "/")
	req := "/" + strings.TrimLeft(reqPath, "/")
	if strings.HasSuffix(strings.ToLower(base), "/v1") && strings.HasPrefix(strings.ToLower(req), "/v1/") {
		req = req[3:]
	} else if strings.HasSuffix(strings.ToLower(base), "/v1") && strings.EqualFold(req, "/v1") {
		req = ""
	}
	if base == "" {
		return req
	}
	return base + req
}
