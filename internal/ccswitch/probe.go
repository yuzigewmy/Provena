package ccswitch

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"research-agent/internal/inference"
)

// ProbeResult reports live connectivity and discovered models for a CC-Switch profile.
type ProbeResult struct {
	OK              bool     `json:"ok"`
	Verification    string   `json:"verification,omitempty"`
	ResolvedBaseURL string   `json:"resolvedBaseUrl,omitempty"`
	AutoCompletedV1 bool     `json:"autoCompletedV1,omitempty"`
	LatencyMs       int64    `json:"latencyMs"`
	Models          []string `json:"models,omitempty"`
	Message         string   `json:"message"`
}

// ProbeProfile tests connectivity for a CC-Switch profile reusing internal/inference.FetchModels
// for OpenAI-compatible gateways and a lightweight models/reachability probe for Anthropic endpoints.
func ProbeProfile(ctx context.Context, profile ResolvedProfile) ProbeResult {
	start := time.Now()
	if profile.AuthMode == AuthModeOAuth {
		if !profile.HasLocalLogin {
			return ProbeResult{
				OK:           false,
				Verification: "unchecked",
				LatencyMs:    time.Since(start).Milliseconds(),
				Message:      "未检测到 .provena 隔离 OAuth 登录凭证文件，尚未完成本地登录。",
			}
		}
		return ProbeResult{
			OK:           true,
			Verification: "local_only",
			LatencyMs:    time.Since(start).Milliseconds(),
			Message:      "仅检测到 .provena 本地隔离登录文件（本地检查通过，未连接远端验证鉴权是否有效）。",
		}
	}
	if !profile.HasAPIKey {
		return ProbeResult{
			OK:           false,
			Verification: "unchecked",
			LatencyMs:    time.Since(start).Milliseconds(),
			Message:      "该档案尚未填写 API Key。",
		}
	}
	baseURL := strings.TrimSpace(profile.BaseURL)
	if baseURL == "" {
		return ProbeResult{OK: false, Verification: "unchecked", Message: "该档案未填写接口地址（BaseURL）。"}
	}
	if _, err := inference.ValidateBaseURL(baseURL); err != nil {
		return ProbeResult{OK: false, Verification: "failed", Message: err.Error()}
	}

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Anthropic-compatible endpoints use /v1/models with x-api-key header.
	if profile.AppType == AppClaude && strings.Contains(strings.ToLower(baseURL), "anthropic") {
		target := strings.TrimRight(baseURL, "/")
		if !strings.HasSuffix(target, "/v1") {
			target += "/v1"
		}
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target+"/models", nil)
		if err != nil {
			return ProbeResult{OK: false, Verification: "failed", Message: err.Error()}
		}
		if profile.APIKey != "" {
			req.Header.Set("x-api-key", profile.APIKey)
			req.Header.Set("Authorization", "Bearer "+profile.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		latency := time.Since(start).Milliseconds()
		if err != nil {
			if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
				return ProbeResult{OK: false, Verification: "failed", LatencyMs: latency, Message: "连接探测超时，请检查网络或中转地址。"}
			}
			return ProbeResult{OK: false, Verification: "failed", LatencyMs: latency, Message: "无法连接到服务地址，请核对接口配置。"}
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return ProbeResult{
				OK:              true,
				Verification:    "passed",
				ResolvedBaseURL: baseURL,
				LatencyMs:       latency,
				Message:         "Anthropic 兼容端点连通性验证通过。",
			}
		}
		return ProbeResult{
			OK:              false,
			Verification:    "failed",
			ResolvedBaseURL: baseURL,
			LatencyMs:       latency,
			Message:         "端点返回非 2xx 状态，请检查 API Key 与接口地址。",
		}
	}

	resolvedURL, autoV1, models, err := inference.FetchModels(probeCtx, baseURL, profile.APIKey)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{
			OK:           false,
			Verification: "failed",
			LatencyMs:    latency,
			Message:      err.Error(),
		}
	}
	return ProbeResult{
		OK:              true,
		Verification:    "passed",
		ResolvedBaseURL: resolvedURL,
		AutoCompletedV1: autoV1,
		LatencyMs:       latency,
		Models:          models,
		Message:         "端点连通性验证通过。",
	}
}
