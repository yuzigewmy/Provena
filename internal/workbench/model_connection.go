package workbench

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"research-agent/internal/inference"
)

const modelConnectionPath = "/api/v1/model-connection"

type modelConnectionInfo struct {
	Configured bool `json:"configured"`
	modelSnapshot
	BaseURL      string        `json:"baseUrl,omitempty"`
	HasAPIKey    bool          `json:"hasApiKey,omitempty"`
	CanConfigure bool          `json:"canConfigure,omitempty"`
	Persisted    bool          `json:"persisted,omitempty"`
	ModelOptions []modelOption `json:"modelOptions,omitempty"`
	Catalog      modelCatalog  `json:"catalog"`
}

func newModelConnectionInfo(config HandlerConfig, options []modelOption, workflows workflowModels) modelConnectionInfo {
	return modelConnectionInfo{
		Configured:    config.Model != nil,
		modelSnapshot: snapshotModel(config.Model, "", ""),
		BaseURL:       config.ModelBaseURL,
		HasAPIKey:     config.ModelHasAPIKey,
		CanConfigure:  config.OnModelConfigUpdate != nil,
		ModelOptions:  options,
		Catalog:       describeModelCatalog(options, workflows, config),
	}
}

func buildModelConnectionInfo(config HandlerConfig) modelConnectionInfo {
	editModel := snapshotModel(config.Model, config.EditModelName, config.EditReasoningEffort)
	reviewModel := snapshotModel(config.Model, config.ReviewModelName, config.ReviewReasoningEffort)
	var visionModel modelSnapshot
	if name := strings.TrimSpace(config.VisionModelName); name != "" {
		visionModel = snapshotModel(config.Model, name, config.VisionReasoningEffort)
	}
	var generationRole imageGenerationRole
	if name := strings.TrimSpace(config.ImageModelName); config.Model != nil && name != "" {
		quality := strings.TrimSpace(config.ImageModelQuality)
		if quality == "" {
			quality = "auto"
		}
		generationRole = imageGenerationRole{modelSnapshot: snapshotModel(config.Model, name, ""), quality: quality}
	}
	conversationOptions := configuredModelOptions(config.Model, alternateConversationModelID, config.ConversationModelName, config.ConversationReasoningEffort)
	workflowOptions := configuredModelOptions(config.Model, alternateWorkflowModelID, config.WorkflowModelName, config.WorkflowReasoningEffort)
	flowModels := configureWorkflowModels(workflowOptions, config.WorkflowModelTemplates)
	var connectionOptions []modelOption
	if config.Model != nil {
		connectionOptions = append(connectionOptions, conversationOptions...)
		connectionOptions = append(connectionOptions, workflowOptions[1:]...)
		connectionOptions = append(connectionOptions, modelOption{ID: "review", modelSnapshot: reviewModel}, modelOption{ID: "edit", modelSnapshot: editModel})
		if visionModel.Model != "" {
			connectionOptions = append(connectionOptions, modelOption{ID: visionModelID, modelSnapshot: visionModel})
		}
		if generationRole.Model != "" {
			connectionOptions = append(connectionOptions, modelOption{ID: imageGenerationModelID,
				ImageQuality: generationRole.quality, modelSnapshot: generationRole.modelSnapshot})
		}
	}
	return newModelConnectionInfo(config, connectionOptions, flowModels)
}

func registerModelConnection(mux *http.ServeMux, store *Store, config HandlerConfig, options []modelOption, workflows workflowModels) {
	model := config.Model
	info := newModelConnectionInfo(config, options, workflows)
	mux.HandleFunc("GET "+modelConnectionPath, func(w http.ResponseWriter, r *http.Request) {
		out := info
		if !out.Configured && store != nil {
			store.executorMu.Lock()
			hasCC := store.ccswitch != nil
			store.executorMu.Unlock()
			if hasCC {
				if bindings, err := store.ListExecutorRouting(r.Context(), ""); err == nil {
					for _, b := range bindings {
						if b.Role == "workflow_execute" && b.Configured {
							out.Configured = true
							out.Model = b.ResolvedModel
							out.HasAPIKey = true
							break
						}
					}
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST "+modelConnectionPath+"/test", func(w http.ResponseWriter, r *http.Request) {
		testModelConnection(w, r, model, options)
	})
	mux.HandleFunc("POST "+modelConnectionPath+"/config", func(w http.ResponseWriter, r *http.Request) {
		if config.OnModelConfigUpdate == nil {
			writeError(w, http.StatusNotImplemented, "MODEL_CONFIG_UNSUPPORTED", "当前运行模式不支持在线修改模型配置。")
			return
		}
		var input *ModelConfigInput
		if !readJSON(w, r, &input, 4096) {
			return
		}
		if input == nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提交有效的模型配置 JSON 对象。")
			return
		}
		updated, status, code, msg := config.OnModelConfigUpdate(*input)
		if status != http.StatusOK {
			writeError(w, status, code, msg)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST "+modelConnectionPath+"/discover", func(w http.ResponseWriter, r *http.Request) {
		if config.OnModelDiscover == nil {
			writeError(w, http.StatusNotImplemented, "MODEL_DISCOVER_UNSUPPORTED", "当前运行模式不支持在线探测模型列表。")
			return
		}
		var input *ModelDiscoverInput
		if !readJSON(w, r, &input, 4096) {
			return
		}
		if input == nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提交有效的探测参数 JSON 对象。")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		report, status, code, msg := config.OnModelDiscover(ctx, *input)
		if status != http.StatusOK {
			writeError(w, status, code, msg)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, report)
	})
	mux.HandleFunc(modelConnectionPath, methodNotAllowed("GET, HEAD"))
	mux.HandleFunc(modelConnectionPath+"/test", methodNotAllowed("POST"))
	mux.HandleFunc(modelConnectionPath+"/config", methodNotAllowed("POST"))
	mux.HandleFunc(modelConnectionPath+"/discover", methodNotAllowed("POST"))
}

func modelTestTimeout(id string) time.Duration {
	if id == imageGenerationModelID {
		return imageGenerationTimeout
	}
	return 30 * time.Second
}

func testModelConnection(w http.ResponseWriter, r *http.Request, model *inference.Client, options []modelOption) {
	var input *struct {
		ModelID string `json:"modelId"`
	}
	if !readJSON(w, r, &input, 1024) {
		return
	}
	if input == nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "请提交一个 JSON 对象以选择要测试的模型。")
		return
	}
	if model == nil {
		writeError(w, http.StatusServiceUnavailable, "MODEL_UNAVAILABLE", "请先在服务端配置模型连接。")
		return
	}
	if input.ModelID == "" {
		input.ModelID = defaultModelID
	}
	index := slices.IndexFunc(options, func(option modelOption) bool { return option.ID == input.ModelID })
	if index < 0 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "所选模型当前不可用。请重新打开模型连接。")
		return
	}
	option := options[index]
	model = model.ForModel(option.Model, option.ReasoningEffort)

	ctx, cancel := context.WithTimeout(r.Context(), modelTestTimeout(option.ID))
	defer cancel()
	var passed bool
	var err error
	switch option.ID {
	case visionModelID:
		passed, err = checkVisionModel(ctx, model)
	case imageGenerationModelID:
		const size = "1024x1024"
		var body []byte
		body, err = model.GeneratePNG(ctx, "绘制一张白底测试图，图中有一个蓝色圆和一个灰色方块。图中不写文字。", size, option.ImageQuality)
		if err == nil {
			err = validateGeneratedPNG(ctx, size, body)
		}
		passed = err == nil
	default:
		err = model.Stream(ctx, []inference.Message{{Role: "user", Content: "这是一条连接测试，请只回复：正常。"}}, func(text string) error {
			passed = passed || strings.TrimSpace(text) != ""
			return nil
		})
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "MODEL_CONNECTION_TIMEOUT", "模型连接测试超时，请稍后重试。")
	case err == nil && !passed && option.ID == visionModelID:
		writeError(w, http.StatusBadGateway, "VISION_TEST_MISMATCH", "测试图像未能通过识别。请核对模型的图像输入能力和推理档，再试一次。")
	case err != nil && option.ID == imageGenerationModelID:
		writeError(w, http.StatusBadGateway, "IMAGE_TEST_FAILED", "未收到有效的测试图片。请核对生图模型、质量参数和服务配置。")
	case err != nil || !passed:
		writeError(w, http.StatusBadGateway, "MODEL_CONNECTION_FAILED", "模型未完成测试回复。请核对服务地址、模型和凭据后重试。")
	default:
		writeJSON(w, http.StatusOK, struct {
			OK bool `json:"ok"`
		}{OK: true})
	}
}
