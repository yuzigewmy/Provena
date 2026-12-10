package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"research-agent/internal/ccswitch"
)

const (
	maxDirectGeneratedPNGBytes = 8 << 20
	defaultDirectMaxTokens     = 4096
)

var errDirectInvalidGeneratedImage = errors.New("图像生成服务未返回有效的内联 PNG 图像")

// DirectHTTPAdapter handles low-latency 1-shot selection edits, VLM figure critique (StreamImage),
// and async image generation (GeneratePNG) without spawning a CLI subprocess (§3.6).
// Crucially, it routes through the same zero-secret loopback CredentialProxy lease derived from
// cc-switch.db, so users maintain only ONE unified credential configuration across CLI and HTTP.
type DirectHTTPAdapter struct {
	client *http.Client
}

func NewDirectHTTPAdapter() *DirectHTTPAdapter {
	return &DirectHTTPAdapter{
		client: &http.Client{
			Timeout: 4 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (a *DirectHTTPAdapter) Kind() EngineKind {
	return EngineDirectHTTP
}

func (a *DirectHTTPAdapter) Execute(ctx context.Context, inv AdapterInvocation, onEvent func(ExecEvent)) (AdapterOutput, error) {
	if strings.TrimSpace(inv.ProxyBaseURL) == "" || strings.TrimSpace(inv.EphemeralToken) == "" {
		return AdapterOutput{}, errors.New("direct-http 旁路需要绑定配置了 API Key 的 CC-Switch 档案")
	}
	model := strings.TrimSpace(inv.ResolvedModel)
	if model == "" {
		return AdapterOutput{}, errors.New("direct-http 旁路未解析到目标模型名称")
	}

	sessionID := "direct_" + inv.Spec.RunID
	emit := func(ev ExecEvent) {
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now().UTC()
		}
		if ev.SessionID == "" {
			ev.SessionID = sessionID
		}
		if ev.Model == "" {
			ev.Model = model
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}

	emit(ExecEvent{
		Kind:      EventSessionInit,
		SessionID: sessionID,
		Model:     model,
	})

	start := time.Now()
	if inv.Spec.ImageGen != nil {
		pngBytes, err := a.generatePNG(ctx, inv, model)
		if err != nil {
			return AdapterOutput{}, err
		}
		materializeBinaryPrimaryDeliverable(inv.Sandbox, inv.Spec.ExpectedOutputs, pngBytes)
		emit(ExecEvent{
			Kind:       EventUsageDone,
			TurnNumber: 1,
			DurationMs: time.Since(start).Milliseconds(),
		})
		return AdapterOutput{
			SessionID:     sessionID,
			ResolvedModel: model,
			NumTurns:      1,
			GeneratedPNG:  pngBytes,
		}, nil
	}

	var out AdapterOutput
	var err error
	if inv.AppType == ccswitch.AppClaude {
		out, err = a.streamAnthropicMessages(ctx, inv, model, emit)
	} else {
		out, err = a.streamOpenAIChat(ctx, inv, model, emit)
	}
	if err != nil {
		return AdapterOutput{}, err
	}
	out.SessionID = sessionID
	if out.ResolvedModel == "" {
		out.ResolvedModel = model
	}
	out.NumTurns = 1

	materializePrimaryDeliverable(inv.Sandbox, inv.Spec.ExpectedOutputs, out.FinalText, true)

	emit(ExecEvent{
		Kind:         EventUsageDone,
		TurnNumber:   1,
		InputTokens:  out.InputTokens,
		CachedTokens: out.CachedTokens,
		OutputTokens: out.OutputTokens,
		DurationMs:   time.Since(start).Milliseconds(),
	})
	return out, nil
}

func (a *DirectHTTPAdapter) streamAnthropicMessages(
	ctx context.Context,
	inv AdapterInvocation,
	model string,
	emit func(ExecEvent),
) (AdapterOutput, error) {
	maxTokens := inv.Spec.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = defaultDirectMaxTokens
	}

	var userContent any
	if img := inv.Spec.Image; img != nil {
		mediaType, err := normalizeImageMediaType(img.Format)
		if err != nil {
			return AdapterOutput{}, err
		}
		userContent = []map[string]any{
			{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": mediaType,
					"data":       base64.StdEncoding.EncodeToString(img.Data),
				},
			},
			{
				"type": "text",
				"text": inv.Spec.UserPrompt,
			},
		}
	} else {
		userContent = inv.Spec.UserPrompt
	}

	payload := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"stream":     true,
		"messages": []map[string]any{
			{"role": "user", "content": userContent},
		},
	}
	if sys := strings.TrimSpace(inv.Spec.SystemContract); sys != "" {
		payload["system"] = sys
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return AdapterOutput{}, err
	}
	endpoint := strings.TrimRight(inv.ProxyBaseURL, "/") + "/v1/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return AdapterOutput{}, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("x-api-key", inv.EphemeralToken)

	resp, err := a.client.Do(req)
	if err != nil {
		return AdapterOutput{}, fmt.Errorf("模型服务连接失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return AdapterOutput{}, fmt.Errorf("模型服务返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errSnippet)))
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		return AdapterOutput{}, errors.New("模型服务返回了网页内容，请检查网关地址")
	}

	// Non-streaming JSON fallback for gateways that buffer /v1/messages responses.
	if strings.Contains(ct, "application/json") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return AdapterOutput{}, err
		}
		var msg struct {
			Model   string `json:"model"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage struct {
				InputTokens              int `json:"input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				OutputTokens             int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			return AdapterOutput{}, errors.New("无法解析 Anthropic 消息响应")
		}
		var textBuilder strings.Builder
		for _, c := range msg.Content {
			if c.Type == "text" && c.Text != "" {
				textBuilder.WriteString(c.Text)
				emit(ExecEvent{Kind: EventTextDelta, Text: c.Text})
			}
		}
		return AdapterOutput{
			ResolvedModel: msg.Model,
			InputTokens:   msg.Usage.InputTokens,
			CachedTokens:  msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens,
			OutputTokens:  msg.Usage.OutputTokens,
			FinalText:     textBuilder.String(),
		}, nil
	}

	const maxEvent = 2 << 20
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 16<<10), maxEvent)

	var (
		dataBuf      strings.Builder
		textOut      strings.Builder
		resolvedMdl  = model
		inputTokens  int
		cachedTokens int
		outputTokens int
		sawStop      bool
	)

	processEvent := func(rawPayload string) error {
		payload := strings.TrimSpace(rawPayload)
		if payload == "" || payload == "[DONE]" {
			return nil
		}
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Model string `json:"model"`
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					OutputTokens             int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				Thinking   string `json:"thinking"`
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			return errors.New("模型服务返回了无效的 Anthropic SSE 事件")
		}
		switch ev.Type {
		case "message_start":
			if ev.Message.Model != "" {
				resolvedMdl = ev.Message.Model
			}
			inputTokens += ev.Message.Usage.InputTokens
			cachedTokens += ev.Message.Usage.CacheReadInputTokens + ev.Message.Usage.CacheCreationInputTokens
			outputTokens += ev.Message.Usage.OutputTokens
		case "content_block_delta":
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					textOut.WriteString(ev.Delta.Text)
					emit(ExecEvent{Kind: EventTextDelta, Text: ev.Delta.Text})
				}
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					emit(ExecEvent{Kind: EventThinking, Text: clampUTF8String(ev.Delta.Thinking, maxTelemetryThinkingBytes)})
				}
			}
		case "message_delta":
			if ev.Usage.OutputTokens > 0 {
				outputTokens = ev.Usage.OutputTokens
			}
		case "message_stop":
			sawStop = true
		case "error":
			msg := ev.Error.Message
			if msg == "" {
				msg = "upstream anthropic stream error"
			}
			return errors.New(msg)
		}
		return nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		if val, ok := strings.CutPrefix(line, "data:"); ok {
			if dataBuf.Len()+len(val) >= maxEvent {
				return AdapterOutput{}, errors.New("模型 SSE 事件超出大小上限")
			}
			dataBuf.WriteString(strings.TrimPrefix(val, " "))
			dataBuf.WriteByte('\n')
			continue
		}
		if line == "" && dataBuf.Len() > 0 {
			chunk := dataBuf.String()
			dataBuf.Reset()
			if err := processEvent(chunk); err != nil {
				return AdapterOutput{}, err
			}
		}
	}
	if dataBuf.Len() > 0 {
		if err := processEvent(dataBuf.String()); err != nil {
			return AdapterOutput{}, err
		}
	}
	if err := scanner.Err(); err != nil {
		return AdapterOutput{}, err
	}
	if !sawStop && textOut.Len() == 0 {
		return AdapterOutput{}, io.ErrUnexpectedEOF
	}
	return AdapterOutput{
		ResolvedModel: resolvedMdl,
		InputTokens:   inputTokens,
		CachedTokens:  cachedTokens,
		OutputTokens:  outputTokens,
		FinalText:     textOut.String(),
	}, nil
}

func (a *DirectHTTPAdapter) streamOpenAIChat(
	ctx context.Context,
	inv AdapterInvocation,
	model string,
	emit func(ExecEvent),
) (AdapterOutput, error) {
	maxTokens := inv.Spec.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = defaultDirectMaxTokens
	}

	messages := make([]map[string]any, 0, 2)
	if sys := strings.TrimSpace(inv.Spec.SystemContract); sys != "" {
		messages = append(messages, map[string]any{
			"role":    "system",
			"content": sys,
		})
	}

	if img := inv.Spec.Image; img != nil {
		mediaType, err := normalizeImageMediaType(img.Format)
		if err != nil {
			return AdapterOutput{}, err
		}
		dataURI := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
		messages = append(messages, map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": inv.Spec.UserPrompt},
				{"type": "image_url", "image_url": map[string]any{"url": dataURI}},
			},
		})
	} else {
		messages = append(messages, map[string]any{
			"role":    "user",
			"content": inv.Spec.UserPrompt,
		})
	}

	payload := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if effort := strings.TrimSpace(inv.Spec.ReasoningEffort); effort != "" {
		payload["reasoning_effort"] = effort
		payload["max_completion_tokens"] = max(8192, maxTokens+4096)
	} else {
		payload["max_tokens"] = maxTokens
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return AdapterOutput{}, err
	}
	endpoint := strings.TrimRight(inv.ProxyBaseURL, "/") + "/v1/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return AdapterOutput{}, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+inv.EphemeralToken)

	resp, err := a.client.Do(req)
	if err != nil {
		return AdapterOutput{}, fmt.Errorf("模型服务连接失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return AdapterOutput{}, fmt.Errorf("模型服务返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errSnippet)))
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return AdapterOutput{}, errors.New("模型服务返回了网页内容，请检查接口地址是否缺少 /v1")
	}

	const maxEvent = 2 << 20
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 16<<10), maxEvent)

	var (
		dataBuf      strings.Builder
		textOut      strings.Builder
		resolvedMdl  = model
		inputTokens  int
		cachedTokens int
		outputTokens int
		sawDone      bool
	)

	for scanner.Scan() {
		line := scanner.Text()
		if val, ok := strings.CutPrefix(line, "data:"); ok {
			if dataBuf.Len()+len(val) >= maxEvent {
				return AdapterOutput{}, errors.New("模型事件太大")
			}
			dataBuf.WriteString(strings.TrimPrefix(val, " "))
			dataBuf.WriteByte('\n')
			continue
		}
		if line != "" || dataBuf.Len() == 0 {
			continue
		}
		chunk := strings.TrimSpace(dataBuf.String())
		dataBuf.Reset()
		if chunk == "[DONE]" {
			sawDone = true
			break
		}

		var ev struct {
			Model   string          `json:"model"`
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(chunk), &ev); err != nil || (len(ev.Error) != 0 && string(ev.Error) != "null") {
			return AdapterOutput{}, errors.New("模型服务返回了无法使用的 SSE 事件")
		}
		if ev.Model != "" {
			resolvedMdl = ev.Model
		}
		if ev.Usage.PromptTokens > 0 {
			inputTokens = ev.Usage.PromptTokens
		}
		if ev.Usage.PromptTokensDetails.CachedTokens > 0 {
			cachedTokens = ev.Usage.PromptTokensDetails.CachedTokens
		}
		if ev.Usage.CompletionTokens > 0 {
			outputTokens = ev.Usage.CompletionTokens
		}
		if len(ev.Choices) == 0 {
			continue
		}
		choice := ev.Choices[0]
		if choice.Delta.ReasoningContent != "" {
			emit(ExecEvent{Kind: EventThinking, Text: clampUTF8String(choice.Delta.ReasoningContent, maxTelemetryThinkingBytes)})
		}
		if choice.Delta.Content != "" {
			textOut.WriteString(choice.Delta.Content)
			emit(ExecEvent{Kind: EventTextDelta, Text: choice.Delta.Content})
		}
		if choice.FinishReason != "" && choice.FinishReason != "stop" {
			return AdapterOutput{}, fmt.Errorf("模型未完成本轮: %s", choice.FinishReason)
		}
	}
	if err := scanner.Err(); err != nil {
		return AdapterOutput{}, err
	}
	if !sawDone {
		return AdapterOutput{}, io.ErrUnexpectedEOF
	}
	return AdapterOutput{
		ResolvedModel: resolvedMdl,
		InputTokens:   inputTokens,
		CachedTokens:  cachedTokens,
		OutputTokens:  outputTokens,
		FinalText:     textOut.String(),
	}, nil
}

func (a *DirectHTTPAdapter) generatePNG(ctx context.Context, inv AdapterInvocation, model string) ([]byte, error) {
	gen := inv.Spec.ImageGen
	payload := map[string]any{
		"model":         model,
		"prompt":        gen.Prompt,
		"n":             1,
		"output_format": "png",
	}
	if gen.Size != "" {
		payload["size"] = gen.Size
	}
	if gen.Quality != "" {
		payload["quality"] = gen.Quality
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("无法编码图像生成请求")
	}

	endpoint := strings.TrimRight(inv.ProxyBaseURL, "/") + "/v1/images/generations"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("无法创建图像生成请求")
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+inv.EphemeralToken)

	resp, err := a.client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errors.New("图像生成服务连接失败")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("图像生成服务返回 HTTP %d", resp.StatusCode)
	}
	pngBytes, err := decodeStrictGeneratedPNG(resp.Body)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return pngBytes, err
}

func decodeStrictGeneratedPNG(body io.Reader) ([]byte, error) {
	maxEncoded := base64.StdEncoding.EncodedLen(maxDirectGeneratedPNGBytes)
	maxResponse := maxEncoded + (64 << 10)
	data, err := io.ReadAll(io.LimitReader(body, int64(maxResponse)+1))
	if err != nil {
		return nil, errors.New("无法读取图像生成服务的响应")
	}
	if len(data) > maxResponse {
		return nil, errors.New("图像生成服务的响应过大")
	}
	var response struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &response); err != nil || len(response.Data) != 1 || response.Data[0].B64JSON == "" {
		return nil, errDirectInvalidGeneratedImage
	}
	encoded := response.Data[0].B64JSON
	if len(encoded) > maxEncoded {
		return nil, errors.New("生成图像超过 8 MiB")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(decoded) == 0 {
		return nil, errDirectInvalidGeneratedImage
	}
	if len(decoded) > maxDirectGeneratedPNGBytes {
		return nil, errors.New("生成图像超过 8 MiB")
	}
	return decoded, nil
}

func normalizeImageMediaType(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "png", "image/png":
		return "image/png", nil
	case "jpeg", "jpg", "image/jpeg":
		return "image/jpeg", nil
	default:
		return "", errors.New("模型图像格式无效（仅支持 png 或 jpeg）")
	}
}

func materializeBinaryPrimaryDeliverable(sbx *Sandbox, contracts []OutputContract, raw []byte) {
	if sbx == nil || len(raw) == 0 {
		return
	}
	for _, c := range contracts {
		if !c.Required {
			continue
		}
		rel, err := cleanRelativePath(c.RelPath)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(filepath.ToSlash(rel), "out/") {
			continue
		}
		dst := filepath.Join(sbx.WorkDir, rel)
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		_ = os.WriteFile(dst, raw, 0o600)
		break
	}
}
