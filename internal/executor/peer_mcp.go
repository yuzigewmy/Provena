package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	MaxPeerCriticCallsPerStep = 2
	maxPeerTargetExcerptBytes = 64 << 10 // 64 KiB
)

// PeerCriticSession backs the in-step Streamable HTTP MCP endpoint /internal/mcp/peer-critic/{token} (§3.7).
// It allows the primary execution CLI to consult an independent heterogeneous blind-review engine
// up to MaxPeerCriticCallsPerStep (2) times within a step, reusing the reviewer session via resume.
type PeerCriticSession struct {
	Token       string
	EndpointURL string
	expiresAt   time.Time

	proxy          *CredentialProxy
	runtime        *DefaultRuntime
	parentSandbox  *Sandbox
	parentSpec     TaskSpec
	generatorModel string
	onParentEvent  func(ExecEvent)

	calls           atomic.Int32
	callMu          sync.Mutex
	reviewerSandbox *Sandbox
	reviewerSession string
	closed          atomic.Bool
}

func (r *DefaultRuntime) startPeerCriticSession(
	sbx *Sandbox,
	spec TaskSpec,
	generatorModel string,
	ttl time.Duration,
	onEvent func(ExecEvent),
) (*PeerCriticSession, error) {
	if r == nil || r.proxy == nil {
		return nil, errors.New("peer-critic MCP requires active loopback proxy")
	}
	var randomBytes [24]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(randomBytes[:])
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}

	sess := &PeerCriticSession{
		Token:          token,
		EndpointURL:    r.proxy.Addr() + "/internal/mcp/peer-critic/" + token,
		expiresAt:      time.Now().Add(ttl),
		proxy:          r.proxy,
		runtime:        r,
		parentSandbox:  sbx,
		parentSpec:     spec,
		generatorModel: generatorModel,
		onParentEvent:  onEvent,
	}

	r.proxy.mu.Lock()
	if r.proxy.closed {
		r.proxy.mu.Unlock()
		return nil, errors.New("credential proxy is closed")
	}
	r.proxy.peerRules[token] = sess
	r.proxy.mu.Unlock()
	return sess, nil
}

func (s *PeerCriticSession) Calls() int {
	if s == nil {
		return 0
	}
	return int(s.calls.Load())
}

func (s *PeerCriticSession) Close() {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	if s.proxy != nil {
		s.proxy.mu.Lock()
		delete(s.proxy.peerRules, s.Token)
		s.proxy.mu.Unlock()
	}
	s.cleanupSandboxOnly()
}

func (s *PeerCriticSession) cleanupSandboxOnly() {
	s.callMu.Lock()
	revSbx := s.reviewerSandbox
	s.reviewerSandbox = nil
	s.callMu.Unlock()
	if revSbx != nil {
		_ = revSbx.Cleanup()
	}
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *CredentialProxy) handlePeerCriticMCP(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		http.Error(w, "loopback access only", http.StatusForbidden)
		return
	}

	const prefix = "/internal/mcp/peer-critic/"
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if token == "" {
		http.Error(w, "missing peer-critic session token", http.StatusUnauthorized)
		return
	}

	p.mu.RLock()
	sess := p.peerRules[token]
	closed := p.closed
	p.mu.RUnlock()

	if closed || sess == nil || sess.closed.Load() || time.Now().After(sess.expiresAt) {
		http.Error(w, "peer-critic token expired or revoked", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// Per MCP Streamable HTTP spec, return 405 when server-initiated SSE stream is not offered.
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "server-initiated SSE stream not required", http.StatusMethodNotAllowed)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "failed to read MCP request", http.StatusBadRequest)
		return
	}
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		http.Error(w, "empty JSON-RPC payload", http.StatusBadRequest)
		return
	}

	w.Header().Set("Mcp-Session-Id", token)

	if trimmed[0] == '[' {
		var batch []jsonRPCRequest
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			writeJSONRPC(w, http.StatusBadRequest, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC batch"},
			})
			return
		}
		responses := make([]jsonRPCResponse, 0, len(batch))
		for _, req := range batch {
			if resp, hasReply := sess.dispatchJSONRPC(r.Context(), req); hasReply {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, responses)
		return
	}

	var single jsonRPCRequest
	if err := json.Unmarshal(trimmed, &single); err != nil {
		writeJSONRPC(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC payload"},
		})
		return
	}
	resp, hasReply := sess.dispatchJSONRPC(r.Context(), single)
	if !hasReply {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSONRPC(w, http.StatusOK, resp)
}

func writeJSONRPC(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *PeerCriticSession) dispatchJSONRPC(ctx context.Context, req jsonRPCRequest) (jsonRPCResponse, bool) {
	isNotification := len(bytes.TrimSpace(req.ID)) == 0
	if isNotification || strings.HasPrefix(req.Method, "notifications/") {
		return jsonRPCResponse{}, false
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		proto := "2025-03-26"
		switch params.ProtocolVersion {
		case "2024-11-05", "2025-03-26", "2025-06-18":
			proto = params.ProtocolVersion
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "peer_critic",
					"version": "1.2.0",
				},
			},
		}, true

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "resources/list":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": []any{}}}, true

	case "prompts/list":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": []any{}}}, true

	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": []map[string]any{
					{
						"name":        "consult_peer_reviewer",
						"description": "Consult an independent heterogeneous peer reviewer (read-only) on a research hypothesis, mathematical derivation, experimental setup, or draft file inside the current workspace. Limited to at most 2 calls per step.",
						"inputSchema": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"target_file": map[string]any{
									"type":        "string",
									"description": "Optional relative file path inside the sandbox work directory (for example 'out/deliverable.md' or 'workspace/draft.md') for the reviewer to inspect.",
								},
								"question": map[string]any{
									"type":        "string",
									"description": "Concrete technical question, assumption, derivation, or section you want the peer reviewer to critique.",
								},
							},
							"required": []string{"question"},
						},
					},
				},
			},
		}, true

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "invalid tools/call parameters"},
			}, true
		}
		if callParams.Name != "consult_peer_reviewer" {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32601, Message: "unknown MCP tool: " + callParams.Name},
			}, true
		}
		var args struct {
			TargetFile string `json:"target_file"`
			Question   string `json:"question"`
		}
		_ = json.Unmarshal(callParams.Arguments, &args)
		replyText, isToolErr := s.consultPeerReviewer(ctx, strings.TrimSpace(args.TargetFile), strings.TrimSpace(args.Question))
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{
						"type": "text",
						"text": replyText,
					},
				},
				"isError": isToolErr,
			},
		}, true

	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method},
		}, true
	}
}

func (s *PeerCriticSession) consultPeerReviewer(ctx context.Context, targetFile, question string) (string, bool) {
	if question == "" {
		return "question 参数不能为空。", true
	}

	s.callMu.Lock()
	defer s.callMu.Unlock()

	currentCalls := int(s.calls.Load())
	if currentCalls >= MaxPeerCriticCallsPerStep {
		if strings.EqualFold(s.parentSpec.Language, "en") {
			return fmt.Sprintf("Peer-critic consultation limit reached (%d/%d calls in this step). Synthesize existing feedback and finalize your deliverable.", currentCalls, MaxPeerCriticCallsPerStep), true
		}
		return fmt.Sprintf("步内异构审稿咨询已达单步上限（%d/%d 次），请综合既有审稿意见直接完成交付。", currentCalls, MaxPeerCriticCallsPerStep), true
	}

	var fileExcerpt string
	var cleanTargetRel string
	if targetFile != "" {
		rel, excerpt, readErr := readSafeSandboxExcerpt(s.parentSandbox, targetFile, maxPeerTargetExcerptBytes)
		if readErr != nil {
			return fmt.Sprintf("无法读取沙箱目标文件 %q: %v", targetFile, readErr), true
		}
		cleanTargetRel = rel
		fileExcerpt = excerpt
	}

	callIdx := int(s.calls.Add(1))
	if s.onParentEvent != nil {
		s.onParentEvent(ExecEvent{
			Kind:       EventPeerCritic,
			Timestamp:  time.Now().UTC(),
			ToolName:   "consult_peer_reviewer",
			ToolInput:  cleanTargetRel,
			Text:       clampUTF8String(question, 512),
			TurnNumber: callIdx,
		})
	}

	// Keep any existing reviewer sandbox updated with the latest target file snapshot
	// so `--resume` on the 2nd consultation sees updated content in place.
	if s.reviewerSandbox != nil && cleanTargetRel != "" {
		syncTargetFileToReviewerSandbox(s.parentSandbox, s.reviewerSandbox, cleanTargetRel)
	}

	var promptBuilder strings.Builder
	if strings.EqualFold(s.parentSpec.Language, "en") {
		promptBuilder.WriteString("You are an independent peer reviewer providing a concise, high-signal technical critique mid-step. Focus on logical flaws, unverified assumptions, mathematical/statistical edge cases, and concrete fixes (<= 350 words).\n\n")
		promptBuilder.WriteString("## Author Question\n" + question + "\n")
	} else {
		promptBuilder.WriteString("你是独立的异构同行评审员，在主模型成文/求解中途提供精炼高密度的第二意见。请直指逻辑漏洞、隐含假设缺陷、统计/推导边界风险及具体修正建议（控制在 400 字以内）。\n\n")
		promptBuilder.WriteString("## 主执行模型咨询问题\n" + question + "\n")
	}
	if cleanTargetRel != "" && fileExcerpt != "" {
		promptBuilder.WriteString("\n## Target File (`" + filepath.ToSlash(cleanTargetRel) + "`)\n```\n" + fileExcerpt + "\n```\n")
	}

	var workspaceSnapshots []VersionedFile
	if s.reviewerSandbox == nil {
		workspaceSnapshots = append(workspaceSnapshots, s.parentSpec.WorkspaceFiles...)
		if cleanTargetRel != "" && fileExcerpt != "" {
			workspaceSnapshots = append(workspaceSnapshots, VersionedFile{
				Path:    filepath.ToSlash(filepath.Join("_peer_target", cleanTargetRel)),
				Content: []byte(fileExcerpt),
			})
		}
	}

	revSpec := TaskSpec{
		RunID:             fmt.Sprintf("%s_peer_%d", s.parentSpec.RunID, callIdx),
		ProjectID:         s.parentSpec.ProjectID,
		TaskID:            s.parentSpec.TaskID,
		Language:          s.parentSpec.Language,
		Role:              RoleBlindReview,
		Sandbox:           SandboxReadOnly,
		AllowWebSearch:    s.parentSpec.AllowWebSearch,
		EnablePeerMCP:     false, // Hard block against recursive peer-critic calls
		DisableWarmRepair: true,
		ForbidModelID:     s.generatorModel,
		WaiveAdversarial:  true,
		MaxTurns:          4,
		WallTimeout:       4 * time.Minute,
		SystemContract:    "Provide concise peer-review critique directly in your response.",
		UserPrompt:        promptBuilder.String(),
		BlackboardJSON:    s.parentSpec.BlackboardJSON,
		WorkspaceFiles:    workspaceSnapshots,
		ReadOnlyMaterials: s.parentSpec.ReadOnlyMaterials,
		KeepSandbox:       true,
		ExistingSandbox:   s.reviewerSandbox,
		ResumeSessionID:   s.reviewerSession,
		BeforeDispatch:    s.parentSpec.BeforeDispatch,
	}

	res, err := s.runtime.Run(ctx, revSpec, nil)
	if err != nil {
		return fmt.Sprintf("异构审稿咨询调用失败: %v", err), true
	}
	if res.Sandbox != nil {
		s.reviewerSandbox = res.Sandbox
	}
	if res.SessionID != "" {
		s.reviewerSession = res.SessionID
	}

	reply := strings.TrimSpace(res.FinalText)
	if reply == "" {
		if f, ok := res.Outputs["out/deliverable.md"]; ok {
			reply = strings.TrimSpace(string(f.Content))
		}
	}
	if reply == "" {
		reply = "（评审模型未返回额外异议）"
	}

	if s.onParentEvent != nil {
		zero := 0
		s.onParentEvent(ExecEvent{
			Kind:       EventPeerCritic,
			Timestamp:  time.Now().UTC(),
			Model:      res.ResolvedModel,
			SessionID:  res.SessionID,
			ToolName:   "consult_peer_reviewer",
			ToolOutput: clampUTF8String(reply, MaxTelemetryToolOutputBytes),
			ExitCode:   &zero,
			TurnNumber: callIdx,
		})
	}
	header := fmt.Sprintf("[Peer Reviewer · %s · Engine=%s · Call %d/%d]\n", res.ResolvedModel, res.Engine, callIdx, MaxPeerCriticCallsPerStep)
	return header + reply, false
}

func readSafeSandboxExcerpt(sbx *Sandbox, rawRel string, maxBytes int) (string, string, error) {
	if sbx == nil {
		return "", "", errors.New("sandbox is nil")
	}
	rel, err := cleanRelativePath(rawRel)
	if err != nil {
		return "", "", err
	}
	realWork, err := filepath.EvalSymlinks(sbx.WorkDir)
	if err != nil {
		return "", "", err
	}
	candidate := filepath.Join(realWork, rel)
	linfo, err := os.Lstat(candidate)
	if err != nil {
		return "", "", err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return "", "", errors.New("target file must be a regular file inside sandbox")
	}
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil || !isSubpath(realWork, realTarget) {
		return "", "", errors.New("target file escapes sandbox work directory")
	}
	f, err := os.Open(realTarget)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return "", "", err
	}
	return rel, clampUTF8String(string(data), maxBytes), nil
}

func syncTargetFileToReviewerSandbox(parentSbx, revSbx *Sandbox, cleanRel string) {
	if parentSbx == nil || revSbx == nil || cleanRel == "" {
		return
	}
	_, excerpt, err := readSafeSandboxExcerpt(parentSbx, cleanRel, maxPeerTargetExcerptBytes)
	if err != nil {
		return
	}
	dst := filepath.Join(revSbx.WorkspaceDir, "_peer_target", cleanRel)
	_ = os.MkdirAll(filepath.Dir(dst), 0o700)
	_ = os.Chmod(dst, 0o600)
	_ = os.WriteFile(dst, []byte(excerpt), 0o600)
	_ = os.Chmod(dst, 0o444)
}
