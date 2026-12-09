package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	PeerMCPPathPrefix      = "/internal/mcp/peer-critic/"
	DefaultMaxPeerMCPCalls = 2
	maxPeerTargetFileBytes = 256 << 10
)

// PeerConsultRequest is passed to the heterogeneous peer reviewer backend
// (typically RoleBlindReview running codex exec / claude -p in read-only sandbox).
type PeerConsultRequest struct {
	ParentRunID     string
	ProjectID       string
	WorkDir         string
	TargetRelPath   string
	TargetContent   string
	Question        string
	ResumeSessionID string
}

// PeerConsultResponse is returned to the calling CLI via MCP tools/call.
type PeerConsultResponse struct {
	Critique  string
	Model     string
	SessionID string
}

// PeerConsultFunc executes a single read-only heterogeneous peer review query.
type PeerConsultFunc func(ctx context.Context, req PeerConsultRequest) (PeerConsultResponse, error)

// PeerMCPLease is the per-run handle for /internal/mcp/peer-critic/{runToken}.
type PeerMCPLease struct {
	Token    string
	Endpoint string
	Calls    func() int
	Revoke   func()
}

type peerMCPEntry struct {
	runID           string
	projectID       string
	workDir         string
	maxCalls        int
	onEvent         func(ExecEvent)
	consult         PeerConsultFunc
	calls           atomic.Int64
	revoked         atomic.Bool
	mu              sync.Mutex
	resumeSessionID string
}

// PeerCriticMCPBridge exposes a lightweight Streamable HTTP MCP endpoint
// (/internal/mcp/peer-critic/{runToken}) providing `consult_peer_reviewer`
// without depending on the removed `codex mcp-server` subcommand (ARIS 2026 pattern).
type PeerCriticMCPBridge struct {
	mu          sync.RWMutex
	entries     map[string]*peerMCPEntry
	baseOrigin  string
	standalone  *http.Server
	standaloneL net.Listener
}

func NewPeerCriticMCPBridge(baseOrigin string) *PeerCriticMCPBridge {
	return &PeerCriticMCPBridge{
		entries:    make(map[string]*peerMCPEntry),
		baseOrigin: strings.TrimRight(strings.TrimSpace(baseOrigin), "/"),
	}
}

func (b *PeerCriticMCPBridge) SetBaseOrigin(origin string) {
	b.mu.Lock()
	b.baseOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
	b.mu.Unlock()
}

func (b *PeerCriticMCPBridge) StartStandalone() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.standaloneL != nil {
		return b.baseOrigin, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: b, ReadHeaderTimeout: 10 * time.Second}
	b.standaloneL = ln
	b.standalone = srv
	b.baseOrigin = "http://" + ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	return b.baseOrigin, nil
}

func (b *PeerCriticMCPBridge) Close() error {
	b.mu.Lock()
	for k, e := range b.entries {
		e.revoked.Store(true)
		delete(b.entries, k)
	}
	srv := b.standalone
	b.standalone = nil
	b.standaloneL = nil
	b.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
	return nil
}

// RegisterRun activates a single-run peer-critic MCP endpoint.
func (b *PeerCriticMCPBridge) RegisterRun(runID, projectID, workDir string, maxCalls int, consult PeerConsultFunc, onEvent func(ExecEvent)) (PeerMCPLease, error) {
	if maxCalls <= 0 {
		maxCalls = DefaultMaxPeerMCPCalls
	}
	if consult == nil {
		return PeerMCPLease{}, errors.New("peer critic consult handler is required")
	}
	var raw [20]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return PeerMCPLease{}, err
	}
	token := hex.EncodeToString(raw[:])

	b.mu.Lock()
	origin := b.baseOrigin
	if origin == "" {
		b.mu.Unlock()
		return PeerMCPLease{}, errors.New("peer-critic MCP loopback origin is not initialized")
	}
	entry := &peerMCPEntry{
		runID:     runID,
		projectID: projectID,
		workDir:   workDir,
		maxCalls:  maxCalls,
		onEvent:   onEvent,
		consult:   consult,
	}
	b.entries[token] = entry
	b.mu.Unlock()

	var once sync.Once
	return PeerMCPLease{
		Token:    token,
		Endpoint: origin + PeerMCPPathPrefix + token,
		Calls:    func() int { return int(entry.calls.Load()) },
		Revoke: func() {
			once.Do(func() {
				entry.revoked.Store(true)
				b.mu.Lock()
				delete(b.entries, token)
				b.mu.Unlock()
			})
		},
	}, nil
}

// ServeHTTP handles JSON-RPC 2.0 MCP requests at /internal/mcp/peer-critic/{runToken}.
func (b *PeerCriticMCPBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "loopback access only", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, PeerMCPPathPrefix), "/")
	b.mu.RLock()
	entry := b.entries[token]
	b.mu.RUnlock()
	if entry == nil || entry.revoked.Load() {
		http.Error(w, "invalid or revoked peer-critic token", http.StatusUnauthorized)
		return
	}

	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      any             `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&rpc); err != nil {
		writeRPCError(w, nil, -32700, "invalid JSON-RPC payload")
		return
	}

	switch rpc.Method {
	case "initialize":
		writeRPCResult(w, rpc.ID, map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "provena-peer-critic", "version": "1.2.0"},
		})

	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)

	case "tools/list":
		writeRPCResult(w, rpc.ID, map[string]any{
			"tools": []map[string]any{
				{
					"name":        "consult_peer_reviewer",
					"description": "Consult an independent heterogeneous reviewer model (read-only) mid-step to check hypotheses, mathematical proofs, statistical methodology, or manuscript drafts before final delivery (max 2 calls per step).",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"target_file": map[string]any{"type": "string", "description": "Relative file path inside the sandbox workspace (e.g., out/deliverable.md or workspace/research/contract.md)"},
							"question":    map[string]any{"type": "string", "description": "Specific critique focus or falsification question for the peer reviewer"},
						},
						"required": []string{"question"},
					},
				},
			},
		})

	case "tools/call":
		var params struct {
			Name      string `json:"name"`
			Arguments struct {
				TargetFile string `json:"target_file"`
				Question   string `json:"question"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(rpc.Params, &params); err != nil || params.Name != "consult_peer_reviewer" {
			writeRPCError(w, rpc.ID, -32602, "unknown tool or invalid arguments")
			return
		}
		callNum := entry.calls.Add(1)
		if int(callNum) > entry.maxCalls {
			entry.calls.Add(-1)
			writeRPCResult(w, rpc.ID, map[string]any{
				"isError": true,
				"content": []map[string]string{{
					"type": "text",
					"text": fmt.Sprintf("单步异构审稿咨询已达上限（最多 %d 次），请结合已有反馈完成交付。", entry.maxCalls),
				}},
			})
			return
		}

		content, err := readSandboxRelativeFile(entry.workDir, params.Arguments.TargetFile)
		if err != nil {
			writeRPCResult(w, rpc.ID, map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": err.Error()}},
			})
			return
		}

		entry.mu.Lock()
		prevSession := entry.resumeSessionID
		entry.mu.Unlock()

		resp, err := entry.consult(r.Context(), PeerConsultRequest{
			ParentRunID:     entry.runID,
			ProjectID:       entry.projectID,
			WorkDir:         entry.workDir,
			TargetRelPath:   params.Arguments.TargetFile,
			TargetContent:   content,
			Question:        strings.TrimSpace(params.Arguments.Question),
			ResumeSessionID: prevSession,
		})
		if err != nil {
			writeRPCResult(w, rpc.ID, map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": "步内异构审稿咨询失败：" + err.Error()}},
			})
			return
		}
		if resp.SessionID != "" {
			entry.mu.Lock()
			entry.resumeSessionID = resp.SessionID
			entry.mu.Unlock()
		}
		if entry.onEvent != nil {
			entry.onEvent(ExecEvent{
				Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
				Kind:      EventPeerCritic,
				Model:     resp.Model,
				ToolName:  "consult_peer_reviewer",
				Summary:   fmt.Sprintf("步内异构审稿(%s) #%d: %s", resp.Model, callNum, truncateTelemetry(resp.Critique, 260)),
			})
		}
		writeRPCResult(w, rpc.ID, map[string]any{
			"content": []map[string]string{{
				"type": "text",
				"text": resp.Critique,
			}},
		})

	default:
		writeRPCError(w, rpc.ID, -32601, "method not found")
	}
}

func readSandboxRelativeFile(workDir, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", nil
	}
	cleaned := filepath.Clean(rel)
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", errors.New("target_file must stay inside sandbox workspace")
	}
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	full := filepath.Join(absWork, cleaned)
	relCheck, err := filepath.Rel(absWork, full)
	if err != nil || strings.HasPrefix(relCheck, "..") {
		return "", errors.New("target_file escapes sandbox root")
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", rel, err)
	}
	if len(raw) > maxPeerTargetFileBytes {
		raw = raw[:maxPeerTargetFileBytes]
	}
	return string(raw), nil
}

func writeRPCResult(w http.ResponseWriter, id any, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeRPCError(w http.ResponseWriter, id any, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	})
}
