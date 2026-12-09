package executor

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// MockAdapter is a deterministic Runtime implementation for unit and workflow
// regression tests that exercises TaskSpec, ExecEvent streams, and --resume repair.
type MockAdapter struct {
	mu      sync.Mutex
	Calls   []TaskSpec
	RunFunc func(ctx context.Context, spec TaskSpec, emit func(ExecEvent)) (ExecResult, error)
}

// Run executes the mock adapter and records the received TaskSpec.
func (m *MockAdapter) Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error) {
	m.mu.Lock()
	m.Calls = append(m.Calls, spec)
	fn := m.RunFunc
	m.mu.Unlock()

	var seq int64
	var events []ExecEvent
	emit := func(ev ExecEvent) {
		seq++
		ev.Seq = seq
		if ev.Timestamp == "" {
			ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
		}
		events = append(events, ev)
		if onEvent != nil {
			onEvent(ev)
		}
	}

	if fn != nil {
		res, err := fn(ctx, spec, emit)
		if len(res.Events) == 0 {
			res.Events = events
		}
		if res.RunID == "" {
			res.RunID = spec.RunID
		}
		return res, err
	}

	emit(ExecEvent{Kind: EventSessionInit, Engine: EngineClaudeCLI, SessionID: "mock-session-" + spec.RunID, Model: "mock-model"})
	emit(ExecEvent{Kind: EventTextDelta, Engine: EngineClaudeCLI, Text: "Mock execution completed."})
	emit(ExecEvent{Kind: EventUsageDone, Engine: EngineClaudeCLI, Usage: &UsageStats{InputTokens: 100, CachedTokens: 50, OutputTokens: 40, NumTurns: 1, DurationMs: 5}})

	if spec.ReuseWorkDir != "" {
		outPath := filepath.Join(spec.ReuseWorkDir, "out", "deliverable.md")
		_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
		_ = os.WriteFile(outPath, []byte("Mock execution completed."), 0o600)
	}
	return ExecResult{
		RunID:             spec.RunID,
		Engine:            EngineClaudeCLI,
		ResolvedModel:     "mock-model",
		ComplexityTier:    ComplexityStandard,
		AdversarialStatus: AdversarialNA,
		SessionID:         "mock-session-" + spec.RunID,
		Deliverable:       "Mock execution completed.",
		Usage:             UsageStats{InputTokens: 100, CachedTokens: 50, OutputTokens: 40, NumTurns: 1, DurationMs: 5},
		Events:            events,
	}, nil
}

// ProbeEngines reports mock readiness for all engines.
func (m *MockAdapter) ProbeEngines(_ context.Context) ([]EngineStatus, error) {
	return []EngineStatus{
		{Engine: EngineClaudeCLI, Ready: true, Source: "mock", Version: "mock-2.0", Message: "Mock Claude CLI ready"},
		{Engine: EngineCodexCLI, Ready: true, Source: "mock", Version: "mock-0.174", Message: "Mock Codex CLI ready"},
		{Engine: EngineDirectHTTP, Ready: true, Source: "mock", Version: "direct-http", Message: "Mock direct-http ready"},
	}, nil
}
