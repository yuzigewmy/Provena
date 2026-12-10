package workbench

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"research-agent/internal/executor"
)

const (
	HITLModeCoPilot    = "co-pilot"     // 默认推荐：常规步连跑，三道硬检查点必停待拍板
	HITLModeGateAuto   = "gate-auto"    // 夜间托管：中间检查点自动过门禁推进，四条件 SmartPause 智能熔断
	HITLModeStepByStep = "step-by-step" // 精雕模式：每一步落库后均暂停待研究者审阅
)

const (
	SmartPauseRepairExhausted = "gate_repair_exhausted"
	SmartPauseClaimRefuted    = "core_claim_refuted"
	SmartPauseReviewStalled   = "review_score_stalled"
	SmartPauseBudgetThreshold = "token_budget_threshold"
)

func ValidHITLMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case HITLModeCoPilot, HITLModeGateAuto, HITLModeStepByStep:
		return true
	default:
		return false
	}
}

type ProjectHITLState struct {
	ProjectID         string `json:"projectId"`
	Mode              string `json:"mode"` // "co-pilot" | "gate-auto" | "step-by-step"
	SmartPaused       bool   `json:"smartPaused"`
	SmartPauseReason  string `json:"smartPauseReason,omitempty"`
	SmartPauseMessage string `json:"smartPauseMessage,omitempty"`
	UpdatedAt         string `json:"updatedAt,omitempty"`
}

func (s *Store) projectHITLFilePath(projectID string) string {
	dataRoot := filepath.Dir(s.objectsDir)
	return filepath.Join(dataRoot, "project-hitl", projectID+".json")
}

func (s *Store) GetProjectHITLState(ctx context.Context, projectID string) (ProjectHITLState, error) {
	projectID = strings.TrimSpace(projectID)
	if _, err := s.getProject(ctx, projectID); err != nil {
		return ProjectHITLState{}, err
	}
	return s.readProjectHITLStateDisk(projectID), nil
}

func (s *Store) readProjectHITLStateDisk(projectID string) ProjectHITLState {
	def := ProjectHITLState{
		ProjectID: projectID,
		Mode:      HITLModeCoPilot,
	}
	raw, err := os.ReadFile(s.projectHITLFilePath(projectID))
	if err != nil {
		return def
	}
	var st ProjectHITLState
	if json.Unmarshal(raw, &st) != nil || !ValidHITLMode(st.Mode) {
		return def
	}
	st.ProjectID = projectID
	return st
}

func (s *Store) SaveProjectHITLMode(ctx context.Context, projectID, mode string) (ProjectHITLState, error) {
	projectID = strings.TrimSpace(projectID)
	mode = strings.TrimSpace(mode)
	if !ValidHITLMode(mode) {
		return ProjectHITLState{}, errors.New("不支持的协同档位（可选 co-pilot、gate-auto 或 step-by-step）")
	}
	if _, err := s.getProject(ctx, projectID); err != nil {
		return ProjectHITLState{}, err
	}
	st := s.readProjectHITLStateDisk(projectID)
	st.Mode = mode
	// Switching or re-confirming HITL mode clears any prior SmartPause latch.
	st.SmartPaused = false
	st.SmartPauseReason = ""
	st.SmartPauseMessage = ""
	st.UpdatedAt = time.Now().UTC().Format(createdAtLayout)
	if err := s.writeProjectHITLStateDisk(st); err != nil {
		return ProjectHITLState{}, err
	}
	return st, nil
}

func (s *Store) recordSmartPauseTrip(projectID, reason, message string) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(reason) == "" {
		return
	}
	st := s.readProjectHITLStateDisk(projectID)
	st.SmartPaused = true
	st.SmartPauseReason = reason
	st.SmartPauseMessage = message
	st.UpdatedAt = time.Now().UTC().Format(createdAtLayout)
	_ = s.writeProjectHITLStateDisk(st)
}

func (s *Store) writeProjectHITLStateDisk(st ProjectHITLState) error {
	dst := s.projectHITLFilePath(st.ProjectID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append(raw, '\n'), 0o600)
}

var ledgerRefutedRowPattern = regexp.MustCompile(`(?im)^\|[^|\n]+\|.*\b(?:refuted|falsified)\b.*\|$|^\|[^|\n]+\|.*(?:已推翻|已证伪|证伪).*\|$`)

// EvaluateSmartPause checks the 4 circuit-breaker conditions in `gate-auto` overnight mode (§5.6 #3):
//  1. Single-step deterministic gate warm repair failed 2 consecutive times (`gate_repair_exhausted`);
//  2. A core claim in `research/claim-ledger.md` transitioned to `refuted` (`core_claim_refuted`);
//  3. Multi-round automatic review score stalled or regressed across 2 consecutive rounds (`review_score_stalled`);
//  4. Project model dispatch count reached >= 90% of `max_model_runs` budget (`token_budget_threshold`).
func (s *Store) EvaluateSmartPause(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, projectID string, repairExhausted bool) (tripped bool, reason, message string) {
	if repairExhausted {
		return true, SmartPauseRepairExhausted, "SmartPause 智能熔断：单步确定性门禁连续 2 次热修补仍未通过，已安全挂起等待人工介入。"
	}

	// Condition 2: Check whether claim-ledger.md records any refuted core claim.
	if wf, err := currentWorkspaceFile(ctx, q, projectID, ProjectClaimLedgerPath); err == nil {
		if raw, rErr := s.readObject(wf.SHA256); rErr == nil {
			if ledgerRefutedRowPattern.Match(raw) {
				return true, SmartPauseClaimRefuted, "SmartPause 智能熔断：核心主张账本检出「已推翻 / refuted」负结果，已挂起等待研究者拍板研究树转向分支。"
			}
		}
	}

	// Condition 3: Check latest automatic review for 2 consecutive rounds of stalled/regressed score.
	var roundsJSON string
	if err := q.QueryRowContext(ctx, `SELECT rounds_json FROM automatic_reviews
		WHERE project_id = ? ORDER BY rowid DESC LIMIT 1`, projectID).Scan(&roundsJSON); err == nil && roundsJSON != "" {
		var rounds []automaticReviewRound
		if json.Unmarshal([]byte(roundsJSON), &rounds) == nil && len(rounds) >= 2 {
			prev, curr := rounds[len(rounds)-2], rounds[len(rounds)-1]
			if curr.Score <= prev.Score {
				return true, SmartPauseReviewStalled, fmt.Sprintf("SmartPause 智能熔断：自动审稿总分连续两轮停滞或回落（%g → %g），已安全挂起。", prev.Score, curr.Score)
			}
		}
	}

	// Condition 4: Check project model run budget >= 90% watermark.
	var maxRuns, usedRuns int
	if err := q.QueryRowContext(ctx, `SELECT p.max_model_runs,
		(SELECT COUNT(*) FROM project_model_dispatches d WHERE d.project_id = p.project_id)
		FROM projects p WHERE p.project_id = ?`, projectID).Scan(&maxRuns, &usedRuns); err == nil && maxRuns > 0 {
		threshold := max(1, (maxRuns*9+9)/10) // ceil(0.9 * maxRuns)
		if usedRuns >= threshold {
			return true, SmartPauseBudgetThreshold, fmt.Sprintf("SmartPause 智能熔断：项目模型调用水位（%d/%d）已触及 90%% 预算警戒线，已安全挂起。", usedRuns, maxRuns)
		}
	}

	return false, "", ""
}

// TraceEntry is a single normalized CLI/HTTP execution event persisted and streamed via `/tasks/{taskId}/trace`.
type TraceEntry struct {
	Seq     int                `json:"seq"`
	TaskID  string             `json:"taskId"`
	Engine  string             `json:"engine,omitempty"`
	Role    string             `json:"role,omitempty"`
	Event   executor.ExecEvent `json:"event"`
}

type activeTraceStream struct {
	mu          sync.Mutex
	active      bool
	engine      string
	role        string
	events      []TraceEntry
	subscribers map[chan TraceEntry]struct{}
	doneCh      chan struct{}
}

type executorTraceHub struct {
	mu      sync.Mutex
	streams map[string]*activeTraceStream // key: projectID + "/" + taskID
}

func traceStreamKey(projectID, taskID string) string {
	return strings.TrimSpace(projectID) + "/" + strings.TrimSpace(taskID)
}

func (s *Store) traceLogFilePath(projectID, taskID string) string {
	dataRoot := filepath.Dir(s.objectsDir)
	safeProj := sanitizePathToken(projectID)
	safeTask := sanitizePathToken(taskID)
	return filepath.Join(dataRoot, "traces", safeProj, safeTask+".jsonl")
}

func sanitizePathToken(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func (s *Store) BeginTaskTrace(projectID, taskID, engine, role string) {
	if s == nil || taskID == "" {
		return
	}
	key := traceStreamKey(projectID, taskID)
	s.traceHub.mu.Lock()
	if s.traceHub.streams == nil {
		s.traceHub.streams = make(map[string]*activeTraceStream)
	}
	st := &activeTraceStream{
		active:      true,
		engine:      engine,
		role:        role,
		subscribers: make(map[chan TraceEntry]struct{}),
		doneCh:      make(chan struct{}),
	}
	s.traceHub.streams[key] = st
	s.traceHub.mu.Unlock()

	logPath := s.traceLogFilePath(projectID, taskID)
	_ = os.MkdirAll(filepath.Dir(logPath), 0o700)
	_ = os.Remove(logPath)
}

func (s *Store) AppendTaskTrace(projectID, taskID string, ev executor.ExecEvent) {
	if s == nil || taskID == "" {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	key := traceStreamKey(projectID, taskID)
	s.traceHub.mu.Lock()
	st := s.traceHub.streams[key]
	s.traceHub.mu.Unlock()

	var entry TraceEntry
	if st != nil {
		st.mu.Lock()
		entry = TraceEntry{
			Seq:    len(st.events) + 1,
			TaskID: taskID,
			Engine: st.engine,
			Role:   st.role,
			Event:  ev,
		}
		if len(st.events) < 500 {
			st.events = append(st.events, entry)
		}
		for ch := range st.subscribers {
			select {
			case ch <- entry:
			default:
			}
		}
		st.mu.Unlock()
	} else {
		entry = TraceEntry{Seq: 1, TaskID: taskID, Event: ev}
	}

	if raw, err := json.Marshal(entry); err == nil {
		logPath := s.traceLogFilePath(projectID, taskID)
		_ = os.MkdirAll(filepath.Dir(logPath), 0o700)
		if f, openErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); openErr == nil {
			_, _ = f.Write(append(raw, '\n'))
			_ = f.Close()
		}
	}
}

func (s *Store) EndTaskTrace(projectID, taskID string) {
	if s == nil || taskID == "" {
		return
	}
	key := traceStreamKey(projectID, taskID)
	s.traceHub.mu.Lock()
	st := s.traceHub.streams[key]
	s.traceHub.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.active {
		st.active = false
		close(st.doneCh)
	}
	st.mu.Unlock()
}

func (s *Store) ReadTaskTraceSnapshot(projectID, taskID string) (active bool, entries []TraceEntry) {
	key := traceStreamKey(projectID, taskID)
	s.traceHub.mu.Lock()
	st := s.traceHub.streams[key]
	s.traceHub.mu.Unlock()

	if st != nil {
		st.mu.Lock()
		copied := make([]TraceEntry, len(st.events))
		copy(copied, st.events)
		isAct := st.active
		st.mu.Unlock()
		if len(copied) > 0 || isAct {
			return isAct, copied
		}
	}

	// Fallback to persisted JSONL file on disk across server restarts.
	f, err := os.Open(s.traceLogFilePath(projectID, taskID))
	if err != nil {
		return false, []TraceEntry{}
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 16<<10), 1<<20)
	out := make([]TraceEntry, 0, 32)
	for scanner.Scan() {
		var item TraceEntry
		if json.Unmarshal(scanner.Bytes(), &item) == nil {
			out = append(out, item)
		}
	}
	return false, out
}

func (s *Store) handleGetTaskTrace(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.PathValue("id"))
	taskID := strings.TrimSpace(r.PathValue("taskId"))
	if _, err := s.getProject(r.Context(), projectID); errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	} else if err != nil {
		writeStoreError(w, "load project for trace", err)
		return
	}

	wantsSSE := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") ||
		r.URL.Query().Get("stream") == "1"

	if !wantsSSE {
		active, items := s.ReadTaskTraceSnapshot(projectID, taskID)
		writeJSON(w, http.StatusOK, struct {
			ProjectID string       `json:"projectId"`
			TaskID    string       `json:"taskId"`
			Active    bool         `json:"active"`
			Events    []TraceEntry `json:"events"`
		}{
			ProjectID: projectID,
			TaskID:    taskID,
			Active:    active,
			Events:    items,
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "当前连接不支持 SSE 推流。")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	key := traceStreamKey(projectID, taskID)
	s.traceHub.mu.Lock()
	st := s.traceHub.streams[key]
	s.traceHub.mu.Unlock()

	if st == nil {
		_, historical := s.ReadTaskTraceSnapshot(projectID, taskID)
		for _, item := range historical {
			raw, _ := json.Marshal(item)
			_, _ = fmt.Fprintf(w, "event: trace\ndata: %s\n\n", raw)
		}
		_, _ = fmt.Fprint(w, "event: done\ndata: {\"active\":false}\n\n")
		flusher.Flush()
		return
	}

	subCh := make(chan TraceEntry, 64)
	st.mu.Lock()
	snapshot := make([]TraceEntry, len(st.events))
	copy(snapshot, st.events)
	stillActive := st.active
	if stillActive {
		st.subscribers[subCh] = struct{}{}
	}
	doneCh := st.doneCh
	st.mu.Unlock()

	if stillActive {
		defer func() {
			st.mu.Lock()
			delete(st.subscribers, subCh)
			st.mu.Unlock()
		}()
	}

	lastSeq := 0
	for _, item := range snapshot {
		lastSeq = item.Seq
		raw, _ := json.Marshal(item)
		_, _ = fmt.Fprintf(w, "event: trace\ndata: %s\n\n", raw)
	}
	flusher.Flush()

	if !stillActive {
		_, _ = fmt.Fprint(w, "event: done\ndata: {\"active\":false}\n\n")
		flusher.Flush()
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case item := <-subCh:
			if item.Seq <= lastSeq {
				continue
			}
			lastSeq = item.Seq
			raw, _ := json.Marshal(item)
			_, _ = fmt.Fprintf(w, "event: trace\ndata: %s\n\n", raw)
			flusher.Flush()
		case <-doneCh:
			for {
				select {
				case item := <-subCh:
					if item.Seq > lastSeq {
						lastSeq = item.Seq
						raw, _ := json.Marshal(item)
						_, _ = fmt.Fprintf(w, "event: trace\ndata: %s\n\n", raw)
					}
				default:
					_, _ = fmt.Fprint(w, "event: done\ndata: {\"active\":false}\n\n")
					flusher.Flush()
					return
				}
			}
		}
	}
}

func (s *Store) handleGetProjectHITL(w http.ResponseWriter, r *http.Request) {
	st, err := s.GetProjectHITLState(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
		return
	}
	if err != nil {
		writeStoreError(w, "read project HITL mode", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Store) handlePutProjectHITL(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Mode string `json:"mode"`
	}
	if !readJSON(w, r, &input, 2048) {
		return
	}
	st, err := s.SaveProjectHITLMode(r.Context(), r.PathValue("id"), input.Mode)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "项目不存在。")
	case err != nil:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		writeJSON(w, http.StatusOK, st)
	}
}
