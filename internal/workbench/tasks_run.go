package workbench

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"research-agent/internal/executor"
	"research-agent/internal/inference"
)

//go:embed prompts/research_plan.md
var researchPlanPrompt string

const (
	planTimeout            = 45 * time.Second
	workflowTaskTimeout    = 2 * time.Minute
	automaticReviewTimeout = 15 * time.Minute
	planMaxSize            = 32 << 10
	taskDBLimit            = 5 * time.Second
)

type taskWorkers struct {
	mu           sync.Mutex
	active       map[string]*taskWorker
	managed      bool
	currentModel *inference.Client
	closing      bool
	wg           sync.WaitGroup
}

type taskWorker struct {
	taskID string
	stop   context.CancelFunc
	model  *inference.Client
}

// setRuntimeModel updates the authoritative runtime model managed by NewDynamicHandler
// and propagates it to all active per-project task workers.
func (s *Store) setRuntimeModel(model *inference.Client) {
	workers := &s.tasks
	workers.mu.Lock()
	workers.managed = true
	workers.currentModel = model
	for _, worker := range workers.active {
		worker.model = model
	}
	workers.mu.Unlock()
}

func (s *Store) kickTaskQueue(projectID string, model *inference.Client) {
	workers := &s.tasks
	workers.mu.Lock()
	defer workers.mu.Unlock()
	if workers.closing {
		return
	}
	effectiveModel := model
	if workers.managed {
		effectiveModel = workers.currentModel
	}
	if existing := workers.active[projectID]; existing != nil {
		if !workers.managed && existing.model == nil {
			existing.model = effectiveModel
		}
		return
	}
	if workers.active == nil {
		workers.active = make(map[string]*taskWorker)
	}
	worker := &taskWorker{model: effectiveModel}
	workers.active[projectID] = worker
	workers.wg.Add(1)
	go s.drainTaskQueue(projectID, worker)
}

func (s *Store) drainTaskQueue(projectID string, worker *taskWorker) {
	workers := &s.tasks
	defer workers.wg.Done()
	var currentTask Task
	var currentStop context.CancelFunc
	var hasCurrentTask bool
	defer func() {
		if r := recover(); r != nil {
			slog.Error("task queue worker panicked", "project_id", projectID, "task_id", currentTask.TaskID, "panic", r, "stack", string(debug.Stack()))
			if currentStop != nil {
				currentStop()
			}
			if hasCurrentTask {
				saveCtx, stopSave := context.WithTimeout(context.Background(), taskDBLimit)
				_ = s.finishTask(saveCtx, projectID, currentTask, taskFailed, "后台任务执行遇到意外异常，请重试。", taskResult{})
				stopSave()
			}
			workers.mu.Lock()
			delete(workers.active, projectID)
			workers.mu.Unlock()
		}
	}()
	for {
		workers.mu.Lock()
		if workers.closing {
			delete(workers.active, projectID)
			workers.mu.Unlock()
			return
		}
		model := worker.model
		if workers.managed {
			model = workers.currentModel
		}
		// Hold the lock through the claim so cancellation can always find
		// the new context and a concurrent confirmation cannot lose its wakeup.
		bridgeReady := s.ExecutorBridge() != nil && s.ExecutorBridge().HasConfiguredRoute(context.Background(), projectID, executor.RoleWorkflowExecute)
		claimCtx, stopClaim := context.WithTimeout(context.Background(), taskDBLimit)
		task, err := s.claimQueuedTask(claimCtx, projectID, model != nil || bridgeReady)
		stopClaim()
		if err != nil {
			delete(workers.active, projectID)
			workers.mu.Unlock()
			if !errors.Is(err, sql.ErrNoRows) {
				slog.Error("claim research task", "project_id", projectID, "error", err)
			}
			return
		}
		deadline := planTimeout
		if s.ExecutorBridge() != nil && deadline < 5*time.Minute {
			deadline = 5 * time.Minute
		}
		if task.workflowRunID != "" || task.reviewVersionID != "" || task.selectionEdit || task.findingRecheck {
			deadline = workflowTaskTimeout
			if s.ExecutorBridge() != nil && !task.selectionEdit {
				deadline = 10 * time.Minute
			}
		}
		if task.automaticReview {
			deadline = automaticReviewTimeout
			if s.ExecutorBridge() != nil {
				deadline = 30 * time.Minute
			}
		}
		switch task.Kind {
		case experimentComparisonTask:
			deadline = comparisonTimeout
		case imageReviewTask:
			deadline = imageReviewTimeout
		case imageGenerationTask:
			deadline = imageGenerationTimeout
		}
		ctx, stop := context.WithTimeout(context.Background(), deadline)
		if bridge := s.ExecutorBridge(); bridge != nil {
			sb := executor.SandboxWorkspaceWrite
			role := roleForTask(task)
			if role == executor.RoleBlindReview || role == executor.RoleSelectionEdit {
				sb = executor.SandboxReadOnly
			}
			explicit := task.selectionEdit || task.findingRecheck || task.Kind == focusedResearchTask
			ctx = withExecutorContextWithScope(ctx, bridge, projectID, task.TaskID, role, sb, explicit)
		}
		var usageTracker *taskUsageTracker
		ctx, usageTracker = withTaskUsageTracker(ctx)
		worker.taskID, worker.stop = task.TaskID, stop
		currentTask, currentStop, hasCurrentTask = task, stop, true
		workers.mu.Unlock()

		result, err := s.generateTaskResult(ctx, model, projectID, task)
		if err == nil && task.workflowRunID != "" && !result.pause.ShouldPause {
			if maxOut, reported := usageTracker.snapshot(); reported && maxOut > 0 {
				if proj, pErr := s.getProject(ctx, projectID); pErr == nil && proj.MaxOutputTokens > 0 && maxOut >= int64(proj.MaxOutputTokens) {
					result.pause = SmartPauseDecision{
						ShouldPause: true,
						ReasonCode:  "SMART_PAUSE_BUDGET_CAP",
						Message:     fmt.Sprintf("SmartPause 熔断：单次模型输出达到项目设定的单次上限（本次输出 %d / 上限 %d Output Tokens），已在后继模型步骤前暂停。", maxOut, proj.MaxOutputTokens),
						Observed:    maxOut,
						Threshold:   int64(proj.MaxOutputTokens),
					}
				}
			}
		}
		status, message := planOutcome(ctx.Err(), err, task.TaskID)
		if errors.Is(err, errExecutionScopeChanged) && result.pause.ShouldPause {
			status = taskInterrupted
			message = result.pause.Message
		}
		if status == taskInterrupted && task.Kind == experimentComparisonTask {
			message = "服务关闭中断了指标对比。可按原数据继续。"
		}
		if status == taskFailed {
			switch task.Kind {
			case manuscriptCheckTask:
				message = "稿件检查未完成。请核对已保存的稿件后重新提出检查。"
			case focusedResearchTask:
				message = "聚焦研究未完成。请核对输入和模型连接后重新提出任务。"
			case imageReviewTask:
				message = "图片复查未完成。请核对视觉模型连接后重试。"
				switch {
				case errors.Is(ctx.Err(), context.DeadlineExceeded):
					message = "图片复查超时，请重试。"
				case errors.Is(err, errMaterialImage), errors.Is(err, errImageReviewConnection),
					errors.Is(err, errImageReviewOutput), errors.Is(err, errImageReviewUnverifiable):
					message = err.Error()
				}
			case imageGenerationTask:
				message = "未收到可保存的图片。请核对模型服务中的结果后决定是否重新生成。"
				switch {
				case errors.Is(ctx.Err(), context.DeadlineExceeded):
					message = "等待图片超时。模型服务可能已经处理该请求。"
				case errors.Is(err, errImageGenerationConnection), errors.Is(err, errImageGenerationOutput):
					message = err.Error()
				}
			case experimentComparisonTask:
				message = "未能完成本地计算。请核对数据文件后重新提交。"
				var invalid experimentDataError
				if errors.As(err, &invalid) {
					message = invalid.Error()
				}
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					message = "计算超时。请缩小数据范围后重新提交。"
				}
			}
		}
		if task.workflowRunID != "" && status == taskFailed {
			message = "此步骤未生成成果。检查模型连接后，可从此步骤继续。"
			var invalid workflowOutputError
			if errors.As(err, &invalid) {
				message = invalid.Error() + "可以继续重试此步骤。"
			}
			var gateExhausted *executor.GateRepairExhaustedError
			if ctx.Err() == nil && errors.As(err, &gateExhausted) {
				result.pause = SmartPauseDecision{
					ShouldPause: true,
					ReasonCode:  "SMART_PAUSE_REPAIR_FAILED",
					Message:     fmt.Sprintf("SmartPause 熔断：单步门禁热修已连续 %d 次未通过（上限 %d 次），已在原步骤暂停并保留最后一轮诊断待人工介入。", gateExhausted.Repairs, gateExhausted.MaxRepair),
					Observed:    int64(gateExhausted.Repairs),
					Threshold:   int64(gateExhausted.MaxRepair),
				}
			}
		}
		if task.reviewVersionID != "" && status == taskFailed {
			message = "评审未完成。检查模型连接后，可按原稿版本重试。"
			if errors.Is(err, errManuscriptReviewOutput) {
				message = "评审结果的评分、格式或原文定位有误，可以重试。"
			}
		}
		if task.automaticReview && (status == taskFailed || status == taskInterrupted) {
			message = "多轮审稿中断，可从已保存的进度重试。"
			switch {
			case errors.Is(err, errManuscriptReviewOutput):
				message = "模型返回的评分或问题定位不符合要求，可重试此轮。"
			case errors.Is(err, errAutomaticRevision):
				message = "模型返回的修订不符合已审范围，可从该轮评审结果重试。"
			}
		}
		if task.selectionEdit && status == taskFailed {
			message = "生成修改建议失败，可重新提交。"
			if errors.Is(err, errSelectionOutput) {
				message = "模型没有返回可用的替换建议，可调整要求后重新提交。"
			}
		}
		if task.findingRecheck && (status == taskFailed || status == taskInterrupted) {
			message = "复查未完成，可按已保存的应用版本重试。"
			if errors.Is(err, errFindingRecheckOutput) {
				message = "模型未返回有效的复查结论，可重试。"
			}
		}
		if status == taskFailed && err != nil && s.ExecutorBridge() != nil && !errors.Is(ctx.Err(), context.Canceled) {
			if detail := strings.TrimSpace(err.Error()); detail != "" && !strings.Contains(message, detail) {
				if runes := []rune(detail); len(runes) > 240 {
					detail = string(runes[:240]) + "…"
				}
				message = message + "（原因：" + detail + "）"
			}
		}
		if errors.Is(err, errReviewModelConnection) || errors.Is(err, errEditModelConnection) {
			message = err.Error()
		}
		if errors.Is(err, errModelRunBudgetExceeded) {
			status, message = taskInterrupted, modelRunBudgetMessage
			switch {
			case task.workflowRunID != "":
				message += "可从本步骤继续。"
			case task.automaticReview:
				message += "可从已保存的审稿进度重试。"
			case task.reviewVersionID != "" || task.findingRecheck || task.Kind == imageReviewTask || task.Kind == imageGenerationTask:
				message += "可重试此操作。"
			case !task.selectionEdit || task.SourceTurnID != "":
				status = taskProposed
				message += "请重新确认此任务。"
			default:
				message += "请重新提交修改请求。"
			}
			result.modelBudgetBlocked = true
		}
		stop()
		saveCtx, stopSave := context.WithTimeout(context.Background(), taskDBLimit)
		err = s.finishTask(saveCtx, projectID, task, status, message, result)
		stopSave()
		hasCurrentTask = false
		currentStop = nil
		if err != nil {
			slog.Error("finish research task", "task_id", task.TaskID, "error", err)
		}
	}
}

func (s *Store) stopTaskRun(projectID, taskID string) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	if worker := s.tasks.active[projectID]; worker != nil && worker.taskID == taskID {
		worker.stop()
	}
}

func (workers *taskWorkers) close() {
	workers.mu.Lock()
	workers.closing = true
	for _, worker := range workers.active {
		if worker.stop != nil {
			worker.stop()
		}
	}
	workers.mu.Unlock()
	workers.wg.Wait()
}

type taskResult struct {
	markdown           string
	jsonArtifact       string
	imageMaterial      Material
	findings           []reviewFinding
	topicData          string
	reviewStopReason   string
	modelBudgetBlocked bool
	pause              SmartPauseDecision
	candidate          *workflowCandidate
}

func (s *Store) generateTaskResult(ctx context.Context, model *inference.Client, projectID string, task Task) (taskResult, error) {
	switch task.Kind {
	case manuscriptCheckTask:
		if len(task.Inputs) != 1 {
			return taskResult{}, errors.New("稿件检查缺少有效的稿件输入。")
		}
		return s.runManuscriptCheck(ctx, projectID, task.Inputs[0])
	case experimentComparisonTask:
		if len(task.Inputs) != 1 {
			return taskResult{}, experimentDataError(errExperimentInput.Error())
		}
		return s.runExperimentComparison(ctx, projectID, task.Inputs[0])
	}
	project, err := s.getProject(ctx, projectID)
	if err != nil {
		return taskResult{}, err
	}
	if model != nil {
		model = model.WithBeforeDispatch(func(ctx context.Context) error {
			return s.recordModelDispatch(ctx, projectID, task.TaskID, "")
		})
		if project.MaxOutputTokens > 0 {
			model = model.WithMaxOutputTokens(project.MaxOutputTokens)
		}
	}
	switch task.Kind {
	case imageReviewTask:
		return s.runImageReview(ctx, model, projectID, task)
	case imageGenerationTask:
		return s.runImageGeneration(ctx, model, projectID, task)
	}
	// When v1.2 CC-Switch ExecutorBridge is active for the task role, bypass single-origin
	// ConnectionFingerprint lock so heterogeneous cross-provider review/revision works cleanly.
	bridge := s.ExecutorBridge()
	useBridge := bridge != nil && bridge.HasConfiguredRoute(ctx, projectID, roleForTask(task))
	if task.model.Model != "" && !useBridge {
		if model == nil || task.model.connection != model.ConnectionFingerprint() {
			if task.selectionEdit {
				return taskResult{}, errEditModelConnection
			}
			return taskResult{}, errReviewModelConnection
		}
		model = model.ForModel(task.model.Model, task.model.ReasoningEffort)
	}
	switch {
	case task.automaticReview:
		return s.runAutomaticReview(ctx, model, projectID, task.TaskID)
	case task.reviewVersionID != "":
		return s.generateManuscriptReview(ctx, model, projectID, task)
	case task.findingRecheck:
		markdown, err := s.generateFindingRecheck(ctx, model, projectID, task)
		return taskResult{markdown: markdown}, err
	case task.selectionEdit && len(task.Inputs) > 1:
		markdown, err := s.generateBatchSelectionEdit(ctx, model, projectID, task)
		return taskResult{markdown: markdown}, err
	case task.selectionEdit:
		markdown, err := s.generateSelectionEdit(ctx, model, projectID, task)
		return taskResult{markdown: markdown}, err
	}
	if task.workflowRunID != "" {
		return s.generateWorkflowResult(ctx, model, project, task)
	}
	input := researchTaskInput(project, task.Instruction)
	if task.SourceTurnID != "" {
		source, err := s.taskTurnContext(ctx, projectID, task.SourceTurnID)
		if err != nil {
			return taskResult{}, err
		}
		input += source
	}
	if len(task.Inputs) > 0 {
		excerpts, err := s.taskInputContext(task.Inputs)
		if err != nil {
			return taskResult{}, err
		}
		input += excerpts
	}
	if useBridge {
		systemContract := researchPlanPrompt
		spec := executor.TaskSpec{
			RunID:          task.TaskID,
			ProjectID:      projectID,
			Role:           executor.RoleWorkflowExecute,
			AllowWebSearch: true,
			EnablePeerMCP:  true,
			Skills:         executor.SkillsForWorkflowStep(project.TemplateID, "", false, false),
			SystemContract: systemContract,
			UserPrompt:     input,
			Sandbox:        executor.SandboxWorkspaceWrite,
			MaxOutputBytes: planMaxSize,
		}
		if task.Kind == focusedResearchTask {
			spec.SystemContract = focusedResearchPrompt
			spec.ExplicitScope = true
			spec.WorkspaceFiles = make([]executor.VersionedFile, 0, len(task.Inputs))
			for _, in := range task.Inputs {
				if vf, vErr := s.workspaceVersion(ctx, projectID, in.VersionID); vErr == nil {
					if doc, dErr := s.readWorkspaceDocument(vf); dErr == nil {
						spec.WorkspaceFiles = append(spec.WorkspaceFiles, executor.VersionedFile{
							Path:      vf.Path,
							VersionID: vf.VersionID,
							SHA256:    vf.SHA256,
							Content:   doc.Content,
						})
					}
				}
			}
		}
		res, execErr := bridge.RunTaskWithGate(ctx, spec, nil)
		if execErr != nil {
			return taskResult{}, execErr
		}
		if task.Kind == focusedResearchTask {
			return focusedResearchReport(res.Deliverable, task.Inputs)
		}
		return taskResult{markdown: res.Deliverable}, nil
	}
	if task.Kind == focusedResearchTask {
		analysis, err := streamTaskMarkdown(ctx, model, focusedResearchPrompt, input)
		if err != nil {
			return taskResult{}, err
		}
		return focusedResearchReport(analysis, task.Inputs)
	}
	markdown, err := streamTaskMarkdown(ctx, model, researchPlanPrompt, input)
	return taskResult{markdown: markdown}, err
}

func roleForTask(task Task) executor.Role {
	switch {
	case task.automaticReview, task.reviewVersionID != "":
		return executor.RoleBlindReview
	case task.findingRecheck:
		return executor.RoleRevision
	case task.selectionEdit:
		return executor.RoleSelectionEdit
	case task.Kind == imageReviewTask, task.Kind == imageGenerationTask:
		return executor.RoleMultimodal
	default:
		return executor.RoleWorkflowExecute
	}
}

func researchTaskInput(project Project, instruction string) string {
	input := fmt.Sprintf("项目标题：%q\n项目类型：%q", project.Title, project.TemplateID)
	if project.Goal != "" {
		input += fmt.Sprintf("\n研究目标：%q", project.Goal)
	}
	if project.Deliverables != "" {
		input += fmt.Sprintf("\n预期交付物：%q", project.Deliverables)
	}
	return input + "\n任务要求：\n" + instruction
}

func streamTaskMarkdown(ctx context.Context, model *inference.Client, prompt, input string) (string, error) {
	return streamTaskMarkdownWithBudget(ctx, model, prompt, input, 0)
}

func streamTaskMarkdownWithBudget(ctx context.Context, model *inference.Client, prompt, input string, tokens int) (string, error) {
	return streamTaskText(ctx, model, prompt, input, tokens, planMaxSize)
}

func streamTaskText(ctx context.Context, model *inference.Client, prompt, input string, tokens, outputLimit int) (string, error) {
	if ec, ok := executorContextFrom(ctx); ok && ec.bridge.HasConfiguredRoute(ctx, ec.projectID, ec.role) {
		sb := ec.sandbox
		if sb == "" {
			sb = executor.SandboxWorkspaceWrite
		}
		allowSearch := ec.role != executor.RoleSelectionEdit && ec.role != executor.RoleMultimodal
		maxTurns := 8
		if ec.role == executor.RoleSelectionEdit {
			maxTurns = 2
		}
		spec := executor.TaskSpec{
			RunID:          ec.runID,
			ProjectID:      ec.projectID,
			Role:           ec.role,
			AllowWebSearch: allowSearch,
			EnablePeerMCP:  ec.role == executor.RoleWorkflowExecute,
			ExplicitScope:  ec.explicitScope,
			SystemContract: strings.TrimSpace(prompt),
			UserPrompt:     input,
			Sandbox:        sb,
			MaxTurns:       maxTurns,
			MaxOutputBytes: outputLimit,
		}
		if ec.role == executor.RoleWorkflowExecute {
			applyWorkflowFrozenSpecFromContext(ctx, &spec)
		}
		var (
			res     executor.ExecResult
			execErr error
		)
		if col := workflowCandidateCollectorFrom(ctx); col != nil && ec.role == executor.RoleWorkflowExecute {
			var cand *workflowCandidate
			res, cand, execErr = ec.bridge.runWorkflowTaskWithGate(ctx, spec, workflowGateOptions{allowPublish: true}, nil)
			if execErr == nil {
				if mergeErr := col.add(cand); mergeErr != nil {
					return "", mergeErr
				}
			}
		} else {
			res, execErr = ec.bridge.RunTaskWithGate(ctx, spec, nil)
		}
		if execErr != nil {
			return "", execErr
		}
		text := strings.TrimSpace(res.Deliverable)
		if text == "" {
			return "", errors.New("CLI 执行器未返回有效内容")
		}
		if outputLimit > 0 && len(text) > outputLimit {
			return "", errors.New("task exceeds output limit")
		}
		return text, nil
	}
	if model == nil {
		return "", errModelUnavailable
	}
	messages := []inference.Message{
		{Role: "system", Content: strings.TrimSpace(prompt)},
		{Role: "user", Content: input},
	}
	var output strings.Builder
	err := model.StreamWithBudget(ctx, messages, tokens, func(delta string) error {
		if len(delta) > outputLimit-output.Len() {
			return errors.New("task exceeds output limit")
		}
		output.WriteString(delta)
		return nil
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(output.String()) == "" {
		return "", errors.New("research plan is empty")
	}
	return output.String(), nil
}

func planOutcome(contextErr, generationErr error, taskID string) (status, message string) {
	switch {
	case errors.Is(contextErr, context.Canceled):
		// A persisted cancellation takes precedence when the result is saved.
		return taskInterrupted, "服务关闭中断了此任务。"
	case errors.Is(contextErr, context.DeadlineExceeded):
		slog.Warn("research plan timed out", "task_id", taskID)
		return taskFailed, "生成研究计划超时，可以提议一项新任务。"
	case generationErr != nil:
		// Provider payloads are untrusted and may include sensitive data.
		slog.Warn("research plan generation failed", "task_id", taskID)
		return taskFailed, "未能生成研究计划。请检查模型连接，或提议一项新任务。"
	default:
		return taskSucceeded, ""
	}
}
