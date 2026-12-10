package executor

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MaxJSONLLineBytes caps a single JSONL line from CLI stdout to 4 MiB (§3.3).
const MaxJSONLLineBytes = 4 << 20

const maxToolTelemetryBytes = 512

func truncateTelemetry(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "…"
}

// NormalizeClaudeLine parses a single line from `claude -p --output-format stream-json --verbose`
// into unified ExecEvents, discovered sessionID, model, usage stats, and final result text.
func NormalizeClaudeLine(line []byte) (events []ExecEvent, sessionID string, model string, usage *UsageStats, finalText string, isError bool) {
	trimmed := strings.TrimSpace(string(line))
	if trimmed == "" || trimmed[0] != '{' {
		return nil, "", "", nil, "", false
	}
	var env struct {
		Type       string          `json:"type"`
		Subtype    string          `json:"subtype"`
		SessionID  string          `json:"session_id"`
		Model      string          `json:"model"`
		DurationMs int64           `json:"duration_ms"`
		NumTurns   int             `json:"num_turns"`
		IsError    bool            `json:"is_error"`
		Result     string          `json:"result"`
		Message    json.RawMessage `json:"message"`
		Usage      *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, "", "", nil, "", false
	}
	sessionID = strings.TrimSpace(env.SessionID)
	model = strings.TrimSpace(env.Model)

	switch env.Type {
	case "system":
		if env.Subtype == "init" {
			events = append(events, ExecEvent{
				Kind:      EventSessionInit,
				Engine:    EngineClaudeCLI,
				SessionID: sessionID,
				Model:     model,
				Summary:   fmt.Sprintf("claude-cli 会话已启动（%s）", model),
			})
		}

	case "assistant":
		var msg struct {
			Model string `json:"model"`
			Usage *struct {
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
			Content []struct {
				Type     string          `json:"type"`
				Thinking string          `json:"thinking"`
				Text     string          `json:"text"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
			} `json:"content"`
		}
		if err := json.Unmarshal(env.Message, &msg); err == nil {
			if msg.Usage != nil {
				events = append(events, ExecEvent{Kind: EventUsageDone, Engine: EngineClaudeCLI, SessionID: sessionID,
					Usage:   &UsageStats{NumTurns: 1, OutputTokens: msg.Usage.OutputTokens},
					Summary: fmt.Sprintf("单轮输出 %d token", msg.Usage.OutputTokens)})
			}
			if model == "" && msg.Model != "" {
				model = msg.Model
			}
			for _, block := range msg.Content {
				switch block.Type {
				case "thinking":
					if t := strings.TrimSpace(block.Thinking); t != "" {
						events = append(events, ExecEvent{
							Kind:    EventThinking,
							Engine:  EngineClaudeCLI,
							Summary: truncateTelemetry(t, 280),
						})
					}
				case "tool_use":
					events = append(events, ExecEvent{
						Kind:     EventToolCall,
						Engine:   EngineClaudeCLI,
						ToolName: block.Name,
						Summary:  fmt.Sprintf("%s %s", block.Name, truncateTelemetry(string(block.Input), 240)),
					})
				case "text":
					if block.Text != "" {
						events = append(events, ExecEvent{
							Kind:   EventTextDelta,
							Engine: EngineClaudeCLI,
							Text:   block.Text,
						})
					}
				}
			}
		}

	case "user":
		var msg struct {
			Content []struct {
				Type    string `json:"type"`
				Content any    `json:"content"`
				IsError bool   `json:"is_error"`
			} `json:"content"`
		}
		if err := json.Unmarshal(env.Message, &msg); err == nil {
			for _, block := range msg.Content {
				if block.Type == "tool_result" {
					summary := extractAnyText(block.Content)
					code := 0
					if block.IsError {
						code = 1
					}
					events = append(events, ExecEvent{
						Kind:     EventToolResult,
						Engine:   EngineClaudeCLI,
						ExitCode: &code,
						Summary:  truncateTelemetry(summary, maxToolTelemetryBytes),
					})
				}
			}
		}

	case "result":
		u := &UsageStats{
			NumTurns:   env.NumTurns,
			DurationMs: env.DurationMs,
		}
		if env.Usage != nil {
			u.InputTokens = env.Usage.InputTokens
			u.CachedTokens = env.Usage.CacheReadInputTokens
			u.OutputTokens = env.Usage.OutputTokens
		}
		usage = u
		finalText = env.Result
		isError = env.IsError
		events = append(events, ExecEvent{
			Kind:      EventUsageDone,
			Engine:    EngineClaudeCLI,
			SessionID: sessionID,
			Usage:     u,
			Summary:   fmt.Sprintf("完成 %d 轮 · input=%d cached=%d output=%d", u.NumTurns, u.InputTokens, u.CachedTokens, u.OutputTokens),
		})
	}
	return events, sessionID, model, usage, finalText, isError
}

// NormalizeCodexLine parses a single JSONL line from `codex exec --json`.
func NormalizeCodexLine(line []byte) (events []ExecEvent, threadID string, usage *UsageStats, turnCompleted bool, agentText string) {
	trimmed := strings.TrimSpace(string(line))
	if trimmed == "" || trimmed[0] != '{' {
		return nil, "", nil, false, ""
	}
	var env struct {
		Type     string          `json:"type"`
		ThreadID string          `json:"thread_id"`
		Message  string          `json:"message"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Item  json.RawMessage `json:"item"`
		Usage *struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
			OutputTokens      int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, "", nil, false, ""
	}
	threadID = strings.TrimSpace(env.ThreadID)

	switch env.Type {
	case "thread.started":
		events = append(events, ExecEvent{
			Kind:      EventSessionInit,
			Engine:    EngineCodexCLI,
			SessionID: threadID,
			Summary:   "codex-cli 会话已启动",
		})

	case "item.started":
		var item struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Query   string `json:"query"`
			Tool    string `json:"tool"`
		}
		if err := json.Unmarshal(env.Item, &item); err == nil {
			switch item.Type {
			case "command_execution":
				events = append(events, ExecEvent{
					Kind:     EventToolCall,
					Engine:   EngineCodexCLI,
					ToolName: "Bash",
					Summary:  truncateTelemetry(item.Command, 240),
				})
			case "web_search":
				events = append(events, ExecEvent{
					Kind:     EventToolCall,
					Engine:   EngineCodexCLI,
					ToolName: "WebSearch",
					Summary:  truncateTelemetry(item.Query, 240),
				})
			case "file_change":
				events = append(events, ExecEvent{
					Kind:     EventToolCall,
					Engine:   EngineCodexCLI,
					ToolName: "FileChange",
					Summary:  "正在修改沙箱文件",
				})
			case "mcp_tool_call":
				events = append(events, ExecEvent{
					Kind:     EventToolCall,
					Engine:   EngineCodexCLI,
					ToolName: "MCP:" + item.Tool,
					Summary:  truncateTelemetry(item.Tool, 200),
				})
			}
		}

	case "item.completed":
		var item struct {
			Type             string `json:"type"`
			Text             string `json:"text"`
			Command          string `json:"command"`
			AggregatedOutput string `json:"aggregated_output"`
			ExitCode         *int   `json:"exit_code"`
			Changes          []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(env.Item, &item); err == nil {
			switch item.Type {
			case "reasoning":
				if t := strings.TrimSpace(item.Text); t != "" {
					events = append(events, ExecEvent{
						Kind:    EventThinking,
						Engine:  EngineCodexCLI,
						Summary: truncateTelemetry(t, 280),
					})
				}
			case "agent_message":
				if item.Text != "" {
					agentText = item.Text
					events = append(events, ExecEvent{
						Kind:   EventTextDelta,
						Engine: EngineCodexCLI,
						Text:   item.Text,
					})
				}
			case "command_execution":
				events = append(events, ExecEvent{
					Kind:     EventToolResult,
					Engine:   EngineCodexCLI,
					ToolName: "Bash",
					ExitCode: item.ExitCode,
					Summary:  truncateTelemetry(item.AggregatedOutput, maxToolTelemetryBytes),
				})
			case "file_change":
				paths := make([]string, 0, len(item.Changes))
				for _, c := range item.Changes {
					paths = append(paths, c.Kind+":"+c.Path)
				}
				code := 0
				events = append(events, ExecEvent{
					Kind:     EventToolResult,
					Engine:   EngineCodexCLI,
					ToolName: "FileChange",
					ExitCode: &code,
					Summary:  truncateTelemetry(strings.Join(paths, ", "), maxToolTelemetryBytes),
				})
			}
		}

	case "error":
		msg := strings.TrimSpace(env.Message)
		if msg == "" && env.Error != nil {
			msg = strings.TrimSpace(env.Error.Message)
		}
		if msg != "" {
			events = append(events, ExecEvent{
				Kind:    EventError,
				Engine:  EngineCodexCLI,
				Summary: truncateTelemetry(msg, 320),
				Text:    truncateTelemetry(msg, 600),
			})
		}

	case "turn.failed":
		msg := strings.TrimSpace(env.Message)
		if env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
			msg = strings.TrimSpace(env.Error.Message)
		}
		if msg == "" {
			msg = "codex-cli turn failed"
		}
		events = append(events, ExecEvent{
			Kind:    EventError,
			Engine:  EngineCodexCLI,
			Summary: truncateTelemetry(msg, 320),
			Text:    truncateTelemetry(msg, 600),
		})

	case "turn.completed":
		turnCompleted = true
		u := &UsageStats{NumTurns: 1}
		if env.Usage != nil {
			u.InputTokens = env.Usage.InputTokens
			u.CachedTokens = env.Usage.CachedInputTokens
			u.OutputTokens = env.Usage.OutputTokens
		}
		usage = u
		events = append(events, ExecEvent{
			Kind:   EventUsageDone,
			Engine: EngineCodexCLI,
			Usage:  u,
			Summary: fmt.Sprintf("Codex 轮次完成 · input=%d cached=%d output=%d",
				u.InputTokens, u.CachedTokens, u.OutputTokens),
		})
	}
	return events, threadID, usage, turnCompleted, agentText
}

func extractAnyText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					parts = append(parts, t)
					continue
				}
			}
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, "\n")
	default:
		if raw, err := json.Marshal(x); err == nil {
			return string(raw)
		}
		return fmt.Sprint(x)
	}
}
