package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxTelemetryToolOutputBytes = 512
	maxTelemetryToolInputBytes  = 512
	maxTelemetryThinkingBytes   = 2048
)

// StreamNormalizer translates heterogeneous JSONL stdout streams from claude-cli (stream-json)
// and codex-cli (exec --json) into unified ExecEvent items and an aggregated AdapterOutput (§3.3).
type StreamNormalizer struct {
	mu      sync.Mutex
	engine  EngineKind
	maxTurn int
	onEvent func(ExecEvent)

	sessionID        string
	resolvedModel    string
	sessionEmitted   bool
	usageDoneEmitted bool
	turnCount        int
	turnLimitHit     bool

	inputTokens  int
	cachedTokens int
	outputTokens int
	durationMs   int64

	sawPartialTextDelta bool
	lastAssistantText   string
	resultText          string
	isError             bool
	errorMessage        string
	resultSubtype       string

	toolNamesByID map[string]string
	stderrLines   []string
}

func NewStreamNormalizer(engine EngineKind, defaultModel string, maxTurns int, onEvent func(ExecEvent)) *StreamNormalizer {
	return &StreamNormalizer{
		engine:        engine,
		resolvedModel: strings.TrimSpace(defaultModel),
		maxTurn:       maxTurns,
		onEvent:       onEvent,
		toolNamesByID: make(map[string]string),
	}
}

// FeedLine processes a single stdout or stderr line and returns stopNow=true if the host-side
// MaxTurns guardrail has been exceeded and the subprocess tree should be terminated cleanly.
func (n *StreamNormalizer) FeedLine(stream, rawLine string) (stopNow bool) {
	n.mu.Lock()
	defer n.mu.Unlock()

	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return n.turnLimitHit
	}
	if stream == "stderr" {
		if len(n.stderrLines) < 24 {
			n.stderrLines = append(n.stderrLines, clampUTF8String(trimmed, 512))
		}
		return n.turnLimitHit
	}
	if trimmed[0] != '{' {
		return n.turnLimitHit
	}

	switch n.engine {
	case EngineClaudeCLI:
		n.parseClaudeLine(trimmed)
	case EngineCodexCLI:
		n.parseCodexLine(trimmed)
	}
	return n.turnLimitHit
}

func (n *StreamNormalizer) Summary() AdapterOutput {
	n.mu.Lock()
	defer n.mu.Unlock()

	finalText := n.resultText
	if finalText == "" {
		finalText = n.lastAssistantText
	}
	turns := n.turnCount
	if turns <= 0 && (finalText != "" || n.sessionID != "") {
		turns = 1
	}
	return AdapterOutput{
		SessionID:     n.sessionID,
		ResolvedModel: n.resolvedModel,
		NumTurns:      turns,
		InputTokens:   n.inputTokens,
		CachedTokens:  n.cachedTokens,
		OutputTokens:  n.outputTokens,
		FinalText:     finalText,
	}
}

func (n *StreamNormalizer) TurnLimitExceeded() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.turnLimitHit
}

func (n *StreamNormalizer) ResultError() (isErr bool, subtype, message string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	msg := strings.TrimSpace(n.errorMessage)
	if msg == "" && len(n.stderrLines) > 0 {
		msg = strings.Join(n.stderrLines, "; ")
	}
	return n.isError, n.resultSubtype, msg
}

func (n *StreamNormalizer) DiagnosticStderr() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.stderrLines, "\n")
}

func (n *StreamNormalizer) emitLocked(ev ExecEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if ev.SessionID == "" {
		ev.SessionID = n.sessionID
	}
	if ev.Model == "" {
		ev.Model = n.resolvedModel
	}
	if n.onEvent != nil {
		n.onEvent(ev)
	}
}

func (n *StreamNormalizer) parseClaudeLine(line string) {
	var env struct {
		Type       string          `json:"type"`
		Subtype    string          `json:"subtype"`
		SessionID  string          `json:"session_id"`
		Model      string          `json:"model"`
		DurationMs int64           `json:"duration_ms"`
		NumTurns   int             `json:"num_turns"`
		IsError    bool            `json:"is_error"`
		Result     string          `json:"result"`
		Errors     []string        `json:"errors"`
		Message    json.RawMessage `json:"message"`
		Event      json.RawMessage `json:"event"`
		Usage      struct {
			InputTokens              int `json:"input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			OutputTokens             int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return
	}
	if env.SessionID != "" {
		n.sessionID = env.SessionID
	}
	if env.Model != "" {
		n.resolvedModel = env.Model
	}

	switch env.Type {
	case "system":
		if env.Subtype == "init" && !n.sessionEmitted {
			n.sessionEmitted = true
			n.emitLocked(ExecEvent{
				Kind:      EventSessionInit,
				SessionID: n.sessionID,
				Model:     n.resolvedModel,
			})
		}

	case "stream_event":
		var se struct {
			Type  string `json:"type"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		}
		if json.Unmarshal(env.Event, &se) == nil && se.Type == "content_block_delta" {
			switch se.Delta.Type {
			case "text_delta":
				if se.Delta.Text != "" {
					n.sawPartialTextDelta = true
					n.emitLocked(ExecEvent{Kind: EventTextDelta, Text: se.Delta.Text})
				}
			case "thinking_delta":
				if se.Delta.Thinking != "" {
					n.emitLocked(ExecEvent{Kind: EventThinking, Text: clampUTF8String(se.Delta.Thinking, maxTelemetryThinkingBytes)})
				}
			}
		}

	case "assistant":
		var msg struct {
			Model   string `json:"model"`
			Content []struct {
				Type     string          `json:"type"`
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
				Input    json.RawMessage `json:"input"`
			} `json:"content"`
			Usage struct {
				InputTokens              int `json:"input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				OutputTokens             int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(env.Message, &msg); err != nil {
			return
		}
		if msg.Model != "" {
			n.resolvedModel = msg.Model
		}
		if !n.sessionEmitted && n.sessionID != "" {
			n.sessionEmitted = true
			n.emitLocked(ExecEvent{Kind: EventSessionInit, SessionID: n.sessionID, Model: n.resolvedModel})
		}

		n.turnCount++
		var textParts []string
		for _, block := range msg.Content {
			switch block.Type {
			case "thinking":
				if trimmed := strings.TrimSpace(block.Thinking); trimmed != "" {
					n.emitLocked(ExecEvent{
						Kind:       EventThinking,
						TurnNumber: n.turnCount,
						Text:       clampUTF8String(trimmed, maxTelemetryThinkingBytes),
					})
				}
			case "tool_use":
				if block.ID != "" && block.Name != "" {
					n.toolNamesByID[block.ID] = block.Name
				}
				n.emitLocked(ExecEvent{
					Kind:       EventToolCall,
					TurnNumber: n.turnCount,
					ToolName:   block.Name,
					ToolInput:  summarizeJSONInput(block.Input),
				})
			case "text":
				if block.Text != "" {
					textParts = append(textParts, block.Text)
					if !n.sawPartialTextDelta {
						n.emitLocked(ExecEvent{
							Kind:       EventTextDelta,
							TurnNumber: n.turnCount,
							Text:       block.Text,
						})
					}
				}
			}
		}
		if len(textParts) > 0 {
			n.lastAssistantText = strings.Join(textParts, "")
		}
		if n.maxTurn > 0 && n.turnCount > n.maxTurn {
			n.turnLimitHit = true
		}

	case "user":
		var msg struct {
			Content []struct {
				Type      string          `json:"type"`
				ToolUseID string          `json:"tool_use_id"`
				IsError   bool            `json:"is_error"`
				Content   json.RawMessage `json:"content"`
			} `json:"content"`
		}
		if err := json.Unmarshal(env.Message, &msg); err != nil {
			return
		}
		for _, block := range msg.Content {
			if block.Type != "tool_result" {
				continue
			}
			toolName := n.toolNamesByID[block.ToolUseID]
			exitCode := 0
			if block.IsError {
				exitCode = 1
			}
			n.emitLocked(ExecEvent{
				Kind:       EventToolResult,
				TurnNumber: n.turnCount,
				ToolName:   toolName,
				ToolOutput: clampUTF8String(extractClaudeToolResultText(block.Content), MaxTelemetryToolOutputBytes),
				ExitCode:   &exitCode,
				IsError:    block.IsError,
			})
		}

	case "result":
		n.resultSubtype = env.Subtype
		n.durationMs = env.DurationMs
		if env.NumTurns > 0 {
			n.turnCount = env.NumTurns
		}
		n.inputTokens = env.Usage.InputTokens
		n.cachedTokens = env.Usage.CacheReadInputTokens + env.Usage.CacheCreationInputTokens
		n.outputTokens = env.Usage.OutputTokens
		if env.Result != "" {
			n.resultText = env.Result
		}
		if env.IsError && env.Subtype != "error_max_turns" {
			n.isError = true
			if env.Result != "" {
				n.errorMessage = env.Result
			} else if len(env.Errors) > 0 {
				n.errorMessage = strings.Join(env.Errors, "; ")
			} else {
				n.errorMessage = "claude-cli reported error result (" + env.Subtype + ")"
			}
		}
		n.usageDoneEmitted = true
		n.emitLocked(ExecEvent{
			Kind:         EventUsageDone,
			TurnNumber:   n.turnCount,
			InputTokens:  n.inputTokens,
			CachedTokens: n.cachedTokens,
			OutputTokens: n.outputTokens,
			DurationMs:   n.durationMs,
			IsError:      n.isError,
		})
	}
}

func (n *StreamNormalizer) parseCodexLine(line string) {
	var env struct {
		Type      string `json:"type"`
		ThreadID  string `json:"thread_id"`
		SessionID string `json:"session_id"`
		Model     string `json:"model"`
		Message   string `json:"message"`
		Item      struct {
			ID               string `json:"id"`
			Type             string `json:"type"`
			Text             string `json:"text"`
			Command          string `json:"command"`
			AggregatedOutput string `json:"aggregated_output"`
			ExitCode         *int   `json:"exit_code"`
			Status           string `json:"status"`
			Server           string `json:"server"`
			Tool             string `json:"tool"`
			Query            string `json:"query"`
			Arguments        any    `json:"arguments"`
			Changes          []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
		} `json:"item"`
		Usage struct {
			InputTokens       int `json:"input_tokens"`
			CachedInputTokens int `json:"cached_input_tokens"`
			OutputTokens      int `json:"output_tokens"`
		} `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return
	}
	if env.ThreadID != "" {
		n.sessionID = env.ThreadID
	} else if env.SessionID != "" && n.sessionID == "" {
		n.sessionID = env.SessionID
	}
	if env.Model != "" {
		n.resolvedModel = env.Model
	}

	switch env.Type {
	case "thread.started", "session.created":
		if !n.sessionEmitted {
			n.sessionEmitted = true
			n.emitLocked(ExecEvent{
				Kind:      EventSessionInit,
				SessionID: n.sessionID,
				Model:     n.resolvedModel,
			})
		}

	case "turn.started":
		if n.turnCount == 0 {
			n.turnCount = 1
		} else {
			n.turnCount++
		}
		if n.maxTurn > 0 && n.turnCount > n.maxTurn {
			n.turnLimitHit = true
		}

	case "item.started":
		toolName, toolInput, isAction := classifyCodexItem(env.Item.Type, env.Item.Command, env.Item.Server, env.Item.Tool, env.Item.Query, env.Item.Arguments, env.Item.Changes)
		if isAction {
			if n.turnCount == 0 {
				n.turnCount = 1
			}
			// Each tool round implies an additional agentic model turn; enforce MaxTurns guardrail.
			n.turnCount++
			if n.maxTurn > 0 && n.turnCount > n.maxTurn {
				n.turnLimitHit = true
				return
			}
			n.emitLocked(ExecEvent{
				Kind:       EventToolCall,
				TurnNumber: n.turnCount,
				ToolName:   toolName,
				ToolInput:  clampUTF8String(toolInput, maxTelemetryToolInputBytes),
			})
		}

	case "item.completed":
		switch env.Item.Type {
		case "reasoning":
			if trimmed := strings.TrimSpace(env.Item.Text); trimmed != "" {
				n.emitLocked(ExecEvent{
					Kind:       EventThinking,
					TurnNumber: max(1, n.turnCount),
					Text:       clampUTF8String(trimmed, maxTelemetryThinkingBytes),
				})
			}
		case "agent_message":
			if env.Item.Text != "" {
				n.lastAssistantText = env.Item.Text
				n.resultText = env.Item.Text
				n.emitLocked(ExecEvent{
					Kind:       EventTextDelta,
					TurnNumber: max(1, n.turnCount),
					Text:       env.Item.Text,
				})
			}
		default:
			toolName, toolInput, isAction := classifyCodexItem(env.Item.Type, env.Item.Command, env.Item.Server, env.Item.Tool, env.Item.Query, env.Item.Arguments, env.Item.Changes)
			if isAction {
				output := env.Item.AggregatedOutput
				if output == "" && len(env.Item.Changes) > 0 {
					output = toolInput
				}
				if output == "" && env.Item.Status != "" {
					output = env.Item.Status
				}
				exitCode := env.Item.ExitCode
				if exitCode == nil {
					zero := 0
					if strings.EqualFold(env.Item.Status, "failed") {
						zero = 1
					}
					exitCode = &zero
				}
				isErr := *exitCode != 0 || strings.EqualFold(env.Item.Status, "failed")
				n.emitLocked(ExecEvent{
					Kind:       EventToolResult,
					TurnNumber: max(1, n.turnCount),
					ToolName:   toolName,
					ToolOutput: clampUTF8String(output, MaxTelemetryToolOutputBytes),
					ExitCode:   exitCode,
					IsError:    isErr,
				})
			}
		}

	case "turn.completed":
		n.inputTokens += env.Usage.InputTokens
		n.cachedTokens += env.Usage.CachedInputTokens
		n.outputTokens += env.Usage.OutputTokens
		if n.turnCount == 0 {
			n.turnCount = 1
		}
		n.usageDoneEmitted = true
		n.emitLocked(ExecEvent{
			Kind:         EventUsageDone,
			TurnNumber:   n.turnCount,
			InputTokens:  n.inputTokens,
			CachedTokens: n.cachedTokens,
			OutputTokens: n.outputTokens,
		})

	case "turn.failed", "error":
		n.isError = true
		if env.Error.Message != "" {
			n.errorMessage = env.Error.Message
		} else if env.Message != "" {
			n.errorMessage = env.Message
		}
	}
}

func classifyCodexItem(
	itemType, command, server, tool, query string,
	arguments any,
	changes []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	},
) (toolName, toolInput string, isAction bool) {
	switch itemType {
	case "command_execution":
		return "command_execution", strings.TrimSpace(command), true
	case "file_change":
		parts := make([]string, 0, len(changes))
		for _, ch := range changes {
			if ch.Kind != "" {
				parts = append(parts, ch.Kind+":"+ch.Path)
			} else {
				parts = append(parts, ch.Path)
			}
		}
		return "file_change", strings.Join(parts, ", "), true
	case "mcp_tool_call":
		name := tool
		if server != "" {
			name = fmt.Sprintf("mcp__%s__%s", server, tool)
		}
		rawArgs, _ := json.Marshal(arguments)
		return name, string(rawArgs), true
	case "web_search":
		return "web_search", strings.TrimSpace(query), true
	default:
		return "", "", false
	}
}

func summarizeJSONInput(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err == nil {
		return clampUTF8String(compact.String(), maxTelemetryToolInputBytes)
	}
	return clampUTF8String(string(trimmed), maxTelemetryToolInputBytes)
}

func extractClaudeToolResultText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var direct string
	if json.Unmarshal(trimmed, &direct) == nil {
		return direct
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(trimmed, &blocks) == nil && len(blocks) > 0 {
		parts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(trimmed)
}

func clampUTF8String(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	limit := maxBytes
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
