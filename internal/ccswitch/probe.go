package ccswitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"research-agent/internal/inference"
)

type ProbeReport struct {
	OK              bool     `json:"ok"`
	AppType         string   `json:"appType"`
	ProfileID       string   `json:"profileId"`
	ResolvedBaseURL string   `json:"resolvedBaseUrl,omitempty"`
	AutoCompletedV1 bool     `json:"autoCompletedV1,omitempty"`
	Models          []string `json:"models,omitempty"`
	LatencyMs       int64    `json:"latencyMs"`
	Message         string   `json:"message"`
}

// ProbeProfile validates connectivity and discovers available models for a stored profile.
// It supports both OpenAI-compatible (/v1/models with Bearer) and Anthropic-compatible
// (/v1/models with x-api-key + anthropic-version) gateways.
func (m *Manager) ProbeProfile(ctx context.Context, appType, profileID string) (ProbeReport, error) {
	resolved, err := m.ResolveCredentials(ctx, appType, profileID)
	if err != nil {
		return ProbeReport{}, err
	}
	start := time.Now()
	report := ProbeReport{
		AppType:   resolved.AppType,
		ProfileID: resolved.ID,
	}
	if resolved.AuthMode == AuthModeOfficialLogin {
		report.LatencyMs = time.Since(start).Milliseconds()
		if !resolved.Configured {
			report.Message = "未检测到宿主机官方登录凭据文件。"
			return report, ErrProfileNoAuth
		}
		report.OK = true
		report.ResolvedBaseURL = resolved.BaseURL
		if resolved.Model != "" {
			report.Models = []string{resolved.Model}
		}
		report.Message = "已检测到官方 OAuth 登录态凭据。"
		return report, nil
	}
	if !resolved.Configured {
		return report, ErrProfileNoAuth
	}
	return ProbeEndpoint(ctx, resolved.AppType, resolved.ID, resolved.BaseURL, resolved.APIKey)
}

func ProbeEndpoint(ctx context.Context, appType, profileID, rawBaseURL, apiKey string) (ProbeReport, error) {
	start := time.Now()
	report := ProbeReport{
		AppType:   appType,
		ProfileID: profileID,
	}
	base, err := inference.ValidateBaseURL(rawBaseURL)
	if err != nil {
		report.LatencyMs = time.Since(start).Milliseconds()
		report.Message = err.Error()
		return report, err
	}

	// First try standard OpenAI-compatible /models discovery (also supported by most Anthropic relays).
	resolvedURL, autoV1, models, fetchErr := inference.FetchModels(ctx, rawBaseURL, apiKey)
	if fetchErr == nil {
		report.OK = true
		report.ResolvedBaseURL = resolvedURL
		report.AutoCompletedV1 = autoV1
		report.Models = models
		report.LatencyMs = time.Since(start).Milliseconds()
		report.Message = fmt.Sprintf("连接正常，发现 %d 个模型。", len(models))
		return report, nil
	}

	// If appType == claude, try Anthropic native x-api-key + anthropic-version /v1/models probe.
	if appType == AppClaude {
		anthURL := base.JoinPath("v1", "models").String()
		if strings.HasSuffix(strings.ToLower(strings.TrimRight(base.Path, "/")), "/v1") {
			anthURL = base.JoinPath("models").String()
		}
		if anthModels, anthErr := fetchAnthropicModels(ctx, anthURL, apiKey); anthErr == nil {
			report.OK = true
			report.ResolvedBaseURL = strings.TrimRight(base.String(), "/")
			report.Models = anthModels
			report.LatencyMs = time.Since(start).Milliseconds()
			report.Message = fmt.Sprintf("Anthropic 接口连接正常，发现 %d 个模型。", len(anthModels))
			return report, nil
		}
	}

	report.LatencyMs = time.Since(start).Milliseconds()
	report.Message = fetchErr.Error()
	return report, fetchErr
}

func fetchAnthropicModels(ctx context.Context, endpoint, apiKey string) ([]string, error) {
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接到 Anthropic 模型服务")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Anthropic 模型探测返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if id := strings.TrimSpace(item.ID); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}
