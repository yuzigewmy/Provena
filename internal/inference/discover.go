package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ValidateBaseURL verifies that the model endpoint uses HTTPS or loopback HTTP
// without embedded credentials, query strings, or fragments.
func ValidateBaseURL(raw string) (*url.URL, error) {
	base, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("模型服务地址无效")
	}
	host := base.Hostname()
	if base.Scheme != "https" && (base.Scheme != "http" || (!strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback())) {
		return nil, errors.New("模型服务须使用 HTTPS 或本机 HTTP")
	}
	return base, nil
}

// FetchModels queries the OpenAI-compatible GET /models endpoint.
// If the given baseURL does not end with /v1 and fails (e.g. HTML SPA or 404),
// it automatically retries with /v1 appended.
func FetchModels(ctx context.Context, rawBaseURL, apiKey string) (resolvedBaseURL string, autoV1 bool, modelIDs []string, err error) {
	base, err := ValidateBaseURL(rawBaseURL)
	if err != nil {
		return "", false, nil, err
	}
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	cleanedBase := strings.TrimRight(base.String(), "/")
	ids, status, fetchErr := fetchModelsOnce(ctx, client, base.JoinPath("models").String(), apiKey)
	if fetchErr == nil {
		return cleanedBase, false, ids, nil
	}

	// If auth explicitly failed, retrying /v1 will not help.
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", false, nil, fetchErr
	}

	trimmedPath := strings.TrimRight(base.Path, "/")
	if !strings.HasSuffix(strings.ToLower(trimmedPath), "/v1") {
		v1Base := base.JoinPath("v1")
		if v1IDs, _, v1Err := fetchModelsOnce(ctx, client, v1Base.JoinPath("models").String(), apiKey); v1Err == nil {
			return strings.TrimRight(v1Base.String(), "/"), true, v1IDs, nil
		}
	}

	return "", false, nil, fetchErr
}

func fetchModelsOnce(ctx context.Context, client *http.Client, endpoint, apiKey string) ([]string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New("无法连接到模型服务，请检查网络或服务地址")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, resp.StatusCode, fmt.Errorf("模型服务拒绝访问（HTTP %d），请核对 API 密钥", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("拉取模型列表失败（HTTP %d）", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		return nil, resp.StatusCode, errors.New("接口返回了网页内容而非模型列表，请检查地址是否缺少 /v1")
	}

	const maxBody = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, resp.StatusCode, errors.New("读取模型列表响应失败")
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, resp.StatusCode, errors.New("模型列表响应格式不受支持（非 OpenAI /models JSON 格式）")
	}

	seen := make(map[string]struct{}, len(payload.Data))
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, resp.StatusCode, nil
}
