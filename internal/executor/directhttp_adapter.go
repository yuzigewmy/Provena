package executor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"research-agent/internal/inference"
)

// DirectHTTPAdapter handles EngineDirectHTTP tasks (selection_edit 1s fast rewrite
// and multimodal vision / PaperBanana VLM Critic / image generation) using credentials
// resolved straight from the CC-Switch profile.
type DirectHTTPAdapter struct {
	Client *inference.Client
}

// NewDirectHTTPAdapter constructs a direct-http adapter from a CC-Switch resolved endpoint.
func NewDirectHTTPAdapter(baseURL, model, apiKey, reasoningEffort string) (*DirectHTTPAdapter, error) {
	client, err := inference.New(inference.Config{
		BaseURL:         baseURL,
		Model:           model,
		APIKey:          apiKey,
		ReasoningEffort: reasoningEffort,
	})
	if err != nil {
		return nil, err
	}
	return &DirectHTTPAdapter{Client: client}, nil
}

// Run executes a single-turn streaming completion over direct HTTP.
func (a *DirectHTTPAdapter) Run(ctx context.Context, spec TaskSpec, onEvent func(ExecEvent)) (ExecResult, error) {
	if a == nil || a.Client == nil {
		return ExecResult{}, errors.New("direct-http client is not configured")
	}
	startedAt := time.Now()
	modelName, _ := a.Client.ModelInfo()
	var seq int64
	emit := func(ev ExecEvent) {
		seq++
		ev.Seq = seq
		ev.Engine = EngineDirectHTTP
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
		if onEvent != nil {
			onEvent(ev)
		}
	}
	emit(ExecEvent{Kind: EventSessionInit, Model: modelName, Summary: "direct-http 旁路连接就绪"})

	msgs := make([]inference.Message, 0, 2)
	if strings.TrimSpace(spec.SystemContract) != "" {
		msgs = append(msgs, inference.Message{Role: "system", Content: strings.TrimSpace(spec.SystemContract)})
	}
	msgs = append(msgs, inference.Message{Role: "user", Content: spec.UserPrompt})

	var out strings.Builder
	limit := spec.MaxOutputBytes
	if limit <= 0 {
		limit = 256 << 10
	}
	err := a.Client.Stream(ctx, msgs, func(delta string) error {
		if out.Len()+len(delta) > limit {
			return ErrOutputLimitExceeded
		}
		out.WriteString(delta)
		emit(ExecEvent{Kind: EventTextDelta, Text: delta})
		return nil
	})
	if err != nil {
		return ExecResult{}, err
	}
	dur := time.Since(startedAt).Milliseconds()
	usage := UsageStats{NumTurns: 1, DurationMs: dur}
	emit(ExecEvent{Kind: EventUsageDone, Usage: &usage, Summary: fmt.Sprintf("direct-http 完成 (%dms)", dur)})
	return ExecResult{
		RunID:             spec.RunID,
		Engine:            EngineDirectHTTP,
		ResolvedModel:     modelName,
		ComplexityTier:    ComplexityStandard,
		AdversarialStatus: AdversarialNA,
		Deliverable:       out.String(),
		Usage:             usage,
	}, nil
}

// EvaluateFigureWithVLM implements the step-5 VLM Critic check for PaperBanana
// publication-figure generation using the shared CC-Switch multimodal profile.
func (a *DirectHTTPAdapter) EvaluateFigureWithVLM(ctx context.Context, imageMIME string, imageBytes []byte, caption, criteria string) (string, error) {
	if a == nil || a.Client == nil {
		return "", errors.New("multimodal VLM client is not configured")
	}
	prompt := "你是顶刊学术插图视觉审稿官（PaperBanana VLM Critic）。请严格检查这张科研图表：\n" +
		"1) 是否存在文字重叠、图例遮挡数据或坐标轴标签截断；\n" +
		"2) 配色是否色盲友好（如 Okabe-Ito）且字号在双栏排版下清晰可读；\n" +
		"3) 图中视觉信息是否与图注严格一致、无多余装饰噪音。\n" +
		"请输出 JSON：{\"pass\": true|false, \"issues\": [\"...\"], \"redrawInstructions\": \"...\"}。\n"
	if strings.TrimSpace(caption) != "" {
		prompt += "\n图注：" + strings.TrimSpace(caption)
	}
	if strings.TrimSpace(criteria) != "" {
		prompt += "\n附加规范：" + strings.TrimSpace(criteria)
	}
	format := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(imageMIME), "image/"))
	if format == "jpg" {
		format = "jpeg"
	}
	if format != "png" && format != "jpeg" {
		format = "png"
	}
	var out strings.Builder
	err := a.Client.StreamImage(ctx, prompt, format, imageBytes, 2048, func(delta string) error {
		out.WriteString(delta)
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}
