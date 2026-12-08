package workbench

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"research-agent/internal/inference"
	"research-agent/internal/literature"
)

type ModelConfigInput struct {
	BaseURL         string `json:"baseUrl"`
	APIKey          string `json:"apiKey"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
	KeepAPIKey      bool   `json:"keepApiKey"`
}

type ModelDiscoverInput struct {
	BaseURL         string `json:"baseUrl"`
	APIKey          string `json:"apiKey"`
	ReasoningEffort string `json:"reasoningEffort"`
	KeepAPIKey      bool   `json:"keepApiKey"`
	ProbeAll        *bool  `json:"probeAll,omitempty"`
	MaxProbe        int    `json:"maxProbe,omitempty"`
}

type DiscoveredModel struct {
	ID        string `json:"id"`
	Status    string `json:"status"` // "available" | "unavailable" | "skipped" | "untested"
	LatencyMs int64  `json:"latencyMs,omitempty"`
	Message   string `json:"message,omitempty"`
}

type ModelDiscoverResult struct {
	ResolvedBaseURL string            `json:"resolvedBaseUrl"`
	AutoCompletedV1 bool              `json:"autoCompletedV1,omitempty"`
	Total           int               `json:"total"`
	Tested          int               `json:"tested"`
	AvailableCount  int               `json:"availableCount"`
	Models          []DiscoveredModel `json:"models"`
}

// NewDynamicHandler wraps NewHandler so the local workbench UI can update
// RESEARCH_MODEL_* environment variables, persist them to runScriptPath (e.g. ./dist/run.sh),
// discover and probe available models, and hot-swap the active HTTP handler without restarting.
func NewDynamicHandler(store *Store, webFS fs.FS, initialConfig HandlerConfig, initialAPIKey, runScriptPath string) http.Handler {
	if initialConfig.literature == nil {
		initialConfig.literature = literature.New()
	}
	d := &dynamicHandler{
		store:         store,
		webFS:         webFS,
		config:        initialConfig,
		apiKey:        initialAPIKey,
		runScriptPath: strings.TrimSpace(runScriptPath),
	}
	d.config.OnModelConfigUpdate = d.updateModelConfig
	d.config.OnModelDiscover = d.discoverModels
	store.setRuntimeModel(initialConfig.Model)
	h := NewHandler(store, webFS, d.config)
	d.current.Store(&h)
	return d
}

type dynamicHandler struct {
	updateMu      sync.Mutex
	mu            sync.RWMutex
	store         *Store
	webFS         fs.FS
	config        HandlerConfig
	apiKey        string
	runScriptPath string
	current       atomic.Pointer[http.Handler]
}

func (d *dynamicHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := *d.current.Load()
	h.ServeHTTP(w, r)
}

func sameModelOrigin(a, b string) bool {
	ua, errA := inference.ValidateBaseURL(a)
	ub, errB := inference.ValidateBaseURL(b)
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func (d *dynamicHandler) updateModelConfig(input ModelConfigInput) (modelConnectionInfo, int, string, string) {
	baseURL := strings.TrimSpace(input.BaseURL)
	modelName := strings.TrimSpace(input.Model)
	effort := strings.TrimSpace(input.ReasoningEffort)
	rawKey := strings.TrimSpace(input.APIKey)

	if strings.ContainsAny(baseURL, "\r\n\x00") ||
		strings.ContainsAny(modelName, "\r\n\x00") ||
		strings.ContainsAny(effort, "\r\n\x00") ||
		strings.ContainsAny(rawKey, "\r\n\x00") {
		return modelConnectionInfo{}, http.StatusBadRequest, "INVALID_INPUT", "配置项不能包含换行符或空字符。"
	}

	d.updateMu.Lock()
	defer d.updateMu.Unlock()

	d.mu.RLock()
	currentConfig := d.config
	currentAPIKey := d.apiKey
	d.mu.RUnlock()

	clearing := baseURL == "" && modelName == "" && rawKey == "" && !input.KeepAPIKey
	apiKey := rawKey
	if !clearing && input.KeepAPIKey && apiKey == "" {
		if currentAPIKey != "" && !sameModelOrigin(baseURL, currentConfig.ModelBaseURL) {
			return modelConnectionInfo{}, http.StatusBadRequest, "INVALID_INPUT", "接口地址已更换，为防止泄露原密钥，请重新填写新服务商的 API 密钥。"
		}
		apiKey = currentAPIKey
	}

	var nextModel *inference.Client
	if !clearing {
		var err error
		nextModel, err = inference.New(inference.Config{
			BaseURL:         baseURL,
			Model:           modelName,
			APIKey:          apiKey,
			ReasoningEffort: effort,
		})
		if err != nil {
			return modelConnectionInfo{}, http.StatusBadRequest, "INVALID_INPUT", err.Error()
		}
	} else {
		apiKey = ""
		effort = ""
	}

	persisted := false
	if d.runScriptPath != "" {
		var err error
		persisted, err = updateRunScriptModelEnv(d.runScriptPath, baseURL, apiKey, modelName, effort)
		if err != nil {
			slog.Warn("update run script model env failed", "error", err)
			return modelConnectionInfo{}, http.StatusInternalServerError, "RUN_SCRIPT_UPDATE_FAILED",
				"更新启动脚本失败，请检查服务端运行目录权限后重试。"
		}
	}

	setOrUnsetEnv("RESEARCH_MODEL_BASE_URL", baseURL)
	setOrUnsetEnv("RESEARCH_MODEL_API_KEY", apiKey)
	setOrUnsetEnv("RESEARCH_MODEL_NAME", modelName)
	setOrUnsetEnv("RESEARCH_MODEL_REASONING_EFFORT", effort)

	nextConfig := currentConfig
	nextConfig.Model = nextModel
	nextConfig.ModelBaseURL = baseURL
	nextConfig.ModelHasAPIKey = apiKey != ""
	nextConfig.OnModelConfigUpdate = d.updateModelConfig
	nextConfig.OnModelDiscover = d.discoverModels

	nextHandler := NewHandler(d.store, d.webFS, nextConfig)
	d.mu.Lock()
	d.config = nextConfig
	d.apiKey = apiKey
	d.mu.Unlock()
	d.current.Store(&nextHandler)
	d.store.setRuntimeModel(nextModel)

	if nextModel != nil {
		_ = d.store.ResumeQueuedTasks(context.Background(), nextModel)
	}

	info := buildModelConnectionInfo(nextConfig)
	info.Persisted = persisted
	return info, http.StatusOK, "", ""
}

func (d *dynamicHandler) discoverModels(ctx context.Context, input ModelDiscoverInput) (ModelDiscoverResult, int, string, string) {
	baseURL := strings.TrimSpace(input.BaseURL)
	rawKey := strings.TrimSpace(input.APIKey)
	effort := strings.TrimSpace(input.ReasoningEffort)

	if strings.ContainsAny(baseURL, "\r\n\x00") ||
		strings.ContainsAny(rawKey, "\r\n\x00") ||
		strings.ContainsAny(effort, "\r\n\x00") {
		return ModelDiscoverResult{}, http.StatusBadRequest, "INVALID_INPUT", "配置项不能包含换行符或空字符。"
	}

	d.mu.RLock()
	savedBaseURL := d.config.ModelBaseURL
	savedAPIKey := d.apiKey
	d.mu.RUnlock()

	if baseURL == "" {
		baseURL = savedBaseURL
	}
	if baseURL == "" {
		return ModelDiscoverResult{}, http.StatusBadRequest, "INVALID_INPUT", "请先填写模型服务接口地址。"
	}

	if _, err := inference.ValidateBaseURL(baseURL); err != nil {
		return ModelDiscoverResult{}, http.StatusBadRequest, "INVALID_INPUT", err.Error()
	}

	apiKey := rawKey
	if apiKey == "" && input.KeepAPIKey && savedAPIKey != "" {
		if !sameModelOrigin(baseURL, savedBaseURL) {
			return ModelDiscoverResult{}, http.StatusBadRequest, "INVALID_INPUT", "接口地址已更换，为防止泄露原密钥，请重新填写新服务商的 API 密钥后再探测。"
		}
		apiKey = savedAPIKey
	}

	resolvedBaseURL, autoV1, modelIDs, err := inference.FetchModels(ctx, baseURL, apiKey)
	if err != nil {
		status := http.StatusBadGateway
		code := "MODEL_DISCOVER_FAILED"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "MODEL_DISCOVER_TIMEOUT"
			return ModelDiscoverResult{}, status, code, "拉取模型列表超时，请稍后重试。"
		}
		return ModelDiscoverResult{}, status, code, err.Error()
	}

	if len(modelIDs) == 0 {
		return ModelDiscoverResult{
			ResolvedBaseURL: resolvedBaseURL,
			AutoCompletedV1: autoV1,
			Models:          []DiscoveredModel{},
		}, http.StatusOK, "", ""
	}

	probeAll := true
	if input.ProbeAll != nil {
		probeAll = *input.ProbeAll
	}

	results := make([]DiscoveredModel, len(modelIDs))
	if !probeAll {
		for i, id := range modelIDs {
			results[i] = DiscoveredModel{ID: id, Status: "untested"}
		}
		return ModelDiscoverResult{
			ResolvedBaseURL: resolvedBaseURL,
			AutoCompletedV1: autoV1,
			Total:           len(modelIDs),
			Models:          results,
		}, http.StatusOK, "", ""
	}

	const defaultMaxProbeModels = 20
	const hardMaxProbeModels = 50
	const probeConcurrency = 4
	const perModelTimeout = 18 * time.Second

	probeLimit := defaultMaxProbeModels
	if input.MaxProbe > 0 {
		probeLimit = min(input.MaxProbe, hardMaxProbeModels)
	}

	baseClient, err := inference.New(inference.Config{
		BaseURL:         resolvedBaseURL,
		Model:           modelIDs[0],
		APIKey:          apiKey,
		ReasoningEffort: effort,
	})
	if err != nil {
		return ModelDiscoverResult{}, http.StatusBadRequest, "INVALID_INPUT", err.Error()
	}

	testCount := min(len(modelIDs), probeLimit)
	for i := testCount; i < len(modelIDs); i++ {
		results[i] = DiscoveredModel{
			ID:      modelIDs[i],
			Status:  "skipped",
			Message: fmt.Sprintf("超出单次自动测活上限（%d 个），仍可手动选用", probeLimit),
		}
	}

	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup
	for i := 0; i < testCount; i++ {
		wg.Add(1)
		go func(idx int, modelID string) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("discover model probe panicked", "model_id", modelID, "panic", r, "stack", string(debug.Stack()))
					results[idx] = DiscoveredModel{
						ID:      modelID,
						Status:  "unavailable",
						Message: "模型探测发生异常",
					}
				}
			}()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = DiscoveredModel{ID: modelID, Status: "unavailable", Message: "已取消或超时"}
				return
			}

			probeCtx, cancel := context.WithTimeout(ctx, perModelTimeout)
			defer cancel()

			start := time.Now()
			var passed bool
			client := baseClient.ForModel(modelID, effort)
			streamErr := client.Stream(probeCtx, []inference.Message{
				{Role: "user", Content: "这是一条连接测试，请只回复：正常。"},
			}, func(text string) error {
				passed = passed || strings.TrimSpace(text) != ""
				return nil
			})
			latency := time.Since(start).Milliseconds()

			if streamErr == nil && passed {
				results[idx] = DiscoveredModel{
					ID:        modelID,
					Status:    "available",
					LatencyMs: latency,
				}
				return
			}
			results[idx] = DiscoveredModel{
				ID:        modelID,
				Status:    "unavailable",
				LatencyMs: latency,
				Message:   sanitizeDiscoverProbeError(probeCtx, streamErr, passed),
			}
		}(i, modelIDs[i])
	}
	wg.Wait()

	availableCount := 0
	for _, item := range results {
		if item.Status == "available" {
			availableCount++
		}
	}

	statusRank := func(status string) int {
		switch status {
		case "available":
			return 0
		case "skipped", "untested":
			return 1
		default:
			return 2
		}
	}
	slices.SortFunc(results, func(a, b DiscoveredModel) int {
		if c := cmp.Compare(statusRank(a.Status), statusRank(b.Status)); c != 0 {
			return c
		}
		if a.Status == "available" {
			if c := cmp.Compare(a.LatencyMs, b.LatencyMs); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.ID, b.ID)
	})

	return ModelDiscoverResult{
		ResolvedBaseURL: resolvedBaseURL,
		AutoCompletedV1: autoV1,
		Total:           len(modelIDs),
		Tested:          testCount,
		AvailableCount:  availableCount,
		Models:          results,
	}, http.StatusOK, "", ""
}

func sanitizeDiscoverProbeError(ctx context.Context, err error, passed bool) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "测试超时"
	}
	if err == nil && !passed {
		return "未返回有效文本回复"
	}
	if err == nil {
		return "测试未通过"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HTTP 401"):
		return "鉴权失败（HTTP 401）"
	case strings.Contains(msg, "HTTP 403"):
		return "无权访问（HTTP 403）"
	case strings.Contains(msg, "HTTP 404"):
		return "模型不可用（HTTP 404）"
	case strings.Contains(msg, "HTTP 429"):
		return "触发限流（HTTP 429）"
	case strings.Contains(msg, "HTTP 5"):
		return "服务端错误（HTTP 5xx）"
	case strings.Contains(msg, "HTTP "):
		if idx := strings.Index(msg, "HTTP "); idx >= 0 {
			rest := msg[idx:]
			if len(rest) > 12 {
				rest = rest[:12]
			}
			return "接口报错（" + strings.TrimSpace(rest) + "）"
		}
		return "接口返回异常状态"
	case strings.Contains(msg, "网页内容"):
		return "返回网页而非接口"
	case strings.Contains(msg, "无法使用的事件"):
		return "流式事件格式不兼容"
	case strings.Contains(msg, "模型未完成本轮"):
		return "模型提前中断回复"
	default:
		return "流式连接失败"
	}
}

func setOrUnsetEnv(key, value string) {
	if value == "" {
		_ = os.Unsetenv(key)
		return
	}
	_ = os.Setenv(key, value)
}

func shellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func updateRunScriptModelEnv(scriptPath, baseURL, apiKey, modelName, effort string) (bool, error) {
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	info, err := os.Stat(scriptPath)
	perm := os.FileMode(0o755)
	if err == nil {
		perm = info.Mode().Perm()
	}
	if apiKey != "" {
		perm &= 0o700
		if perm == 0 {
			perm = 0o700
		}
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	filtered := make([]string, 0, len(lines)+4)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "export RESEARCH_MODEL_BASE_URL=") ||
			strings.HasPrefix(trimmed, "export RESEARCH_MODEL_API_KEY=") ||
			strings.HasPrefix(trimmed, "export RESEARCH_MODEL_NAME=") ||
			strings.HasPrefix(trimmed, "export RESEARCH_MODEL_REASONING_EFFORT=") {
			continue
		}
		filtered = append(filtered, line)
	}

	var exports []string
	if baseURL != "" {
		exports = append(exports, "export RESEARCH_MODEL_BASE_URL="+shellSingleQuote(baseURL))
	}
	if apiKey != "" {
		exports = append(exports, "export RESEARCH_MODEL_API_KEY="+shellSingleQuote(apiKey))
	}
	if modelName != "" {
		exports = append(exports, "export RESEARCH_MODEL_NAME="+shellSingleQuote(modelName))
	}
	if effort != "" {
		exports = append(exports, "export RESEARCH_MODEL_REASONING_EFFORT="+shellSingleQuote(effort))
	}

	insertAt := len(filtered)
	for i, line := range filtered {
		if strings.HasPrefix(strings.TrimSpace(line), "exec ") {
			insertAt = i
			break
		}
	}

	result := make([]string, 0, len(filtered)+len(exports))
	result = append(result, filtered[:insertAt]...)
	result = append(result, exports...)
	result = append(result, filtered[insertAt:]...)

	content := strings.Join(result, "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	dir := filepath.Dir(scriptPath)
	tmp, err := os.CreateTemp(dir, ".run-script-*.tmp")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := os.Rename(tmpPath, scriptPath); err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}
	return true, nil
}
