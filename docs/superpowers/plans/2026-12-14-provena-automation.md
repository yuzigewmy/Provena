# Provena 自动化授权与成果验收 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让预览、实际推进及写入结果一致。没有授权不得继续，未通过的稿件不能改变正式引用和共享术语。

**Architecture:** 沿用任务队列、项目事件、工作流事务及 CLI 协调器。分开处理完成后的下一步与未通过的当前步。验收尝试只产生候选，工作台在完成事务中发布。

**Tech Stack:** Go、SQLite、React 19、TypeScript、Vite 8，沿用仓库锁定版本。

**Spec:** [研发方案与版本决策书](2026-12-14-provena-roadmap.md) 第 1–8 节，基线 `df982e5`。

## Global Constraints

- 使用现有构建工具，核对基线为 Go 1.27.4、Node 24.20.0、pnpm 10.34.9。不引入依赖，不做无关重构，保留项目隔离、幂等、旧 API、双语和键盘操作。
- 下列测试、扩展字段和函数为拟议实现。每项先看到预期失败，再复跑同一用例。涉及网页时均执行 `pnpm --dir web run typecheck` 和 `pnpm --dir web run build`，并在临时工作区完成列出的浏览器验收。回归记录归入 `docs/acceptance.md`。
- 每个独立缺陷单独英文提交，测试与对应改动一起交付。文末各任务的英文短句为建议的提交主题，正文列明场景、行为和验证。本文使用仓库相对路径，文件组的共同目录在组首注明。
- 工作台组为 `internal/workbench/`，页面组为 `web/src/`。保留 `workflowRequest`、requestId、expectedRevision、现有 URL、取消优先级、异构评审和项目隔离。
- 先核对 PR #18 对应改动是否已进入实施基线。A1、A2 是第一条工作线，A3 是第二条。测试用临时数据库、固定回包和模拟 CLI，禁止使用个人档案及真实项目。

## Review Focus

1. 自定义顺序、跳过末项、选题确认及区间终点相遇时，不能创建不存在的下一步。A1。
2. 同时取消、暂停、重复继续或进程重启，任务不得复活或重复排队。A1、A2。
3. 每次修复产生的文献不同，最后拒绝或提交冲突时，早先候选不能残留。A3。
4. DOI 真实但正文错配，同一键分布多句，缺摘要或跨语言证据不足不能被包装成已证实。A3。
5. 预览后来源、登录或路由变化，特别是明确不选资料的空列表，不得扩大访问范围。A4。

---


### A1　把逐步模式接入实际推进事务 · W1–2 · 5/2/2 人日

**文件**　工作台 `experiment_store.go`、`executor_schema.go`、`turn_policy.go`、`workflow_topic.go`、`smart_pause.go`。已有行为满足验收条件的文件无需修改。页面 `ExecutorProjectPanel.tsx`、`WorkflowPanel.tsx`、`i18n.ts`。新增 `workflow_hitl_test.go`，参考 `workflow_pause_test.go`、`workflow_range_test.go`、`workflow_launch_durability_test.go`。

**入口**　使用 `POST /api/v1/projects/{id}/workflow`、`/workflow/continue`、`/workflow/select-topic`。项目模式沿用既有 getter/setter，事务中新增 `projectHITLModeInTx(ctx context.Context, tx *sql.Tx, projectID string) (string,error)`，使用该 tx 查询 projects.hitl_mode。缺省 co-pilot。读库出错交回事务，不能被解释成自动授权。

- [ ] 新增 `TestWorkflowHITLAdvancement`。第一步选没有模板检查点的普通步骤，关闭可选确认。逐步模式成功后断言运行 WAITING_CHECKPOINT、下一步排队数 0。重启再确认，重放同 requestId 仍仅有 1 个下一步任务，不同 requestId 搭旧 revision 返回冲突。gate-auto 相同案例直接推进，co-pilot 遵守原检查点。
- [ ] 先执行 `go test -count=1 ./internal/workbench -run 'TestWorkflowHITL|TestWorkflowPause|TestWorkflowRanges|TestWorkflowSkipped|TestTopicWorkflow|TestConversationWorkflow'`，应在普通步骤暂停断言上见到基线差异。
- [ ] 在 `finishWorkflowStep` 中先按实际顺序查找未跳过的后继，再按下表决策。只在最终状态允许时调用 `enqueueWorkflowStep`。现有 `workflowCheckpoints` 的对话授权和人工勾选不能被较宽松模式取消。逐步模式到选题节点必须进入专门选题动作，不可先自动采纳推荐编号。

| 顺序 | 条件 | 结果与继续方式 |
|---|---|---|
| 1 | 完成时已取消或手动暂停竞争 | 沿用原 CANCELLED / PAUSED 转换，最终状态决定是否排队 |
| 2 | 本步未过验收 | 不前移步骤。A2 的可恢复原因停在本步。普通失败沿用原失败状态 |
| 3 | 已成功且没有后继 | COMPLETED，不增加尾部确认 |
| 4 | 需要选择选题 | WAITING_TOPIC_CHOICE，选完按原区间决定是否继续 |
| 5 | 到达指定区间末尾 | RANGE_COMPLETED，显示下个可运行步骤 |
| 6 | 后继被预算或研究风险拦住 | PAUSED，记录原因及下一个待执行步骤。已验收成果保留 |
| 7 | 逐步模式、CONFIRM_ALL 或本轮明确要求的模板确认 | WAITING_CHECKPOINT，继续后从后继开始 |
| 8 | 其他允许的情况 | QUEUED，并且只创建一个后继任务 |

- [ ] 通过现有检查点事件附加 `reason, nextStepKey`。页面显示本轮暂停位置和继续动作。测试改变模式时以完成事务读取的当前值生效，已暂停的工作流必须由人继续。确认日志与 UI 一致，复跑原命令。提交 `fix(workflow): honor project step approval before queuing successors`。

### A2　异常暂停、实际用量和恢复 · W3–5 · 6/2/3 人日

**文件**　工作台 `smart_pause.go`、`experiment_store.go`、`tasks_run.go`、`tasks_store.go`、`experiment_run.go`、`automatic_review_run.go`、`automatic_review_store.go`、`model_run_budget.go`、`executor_bridge.go`。执行器核对 `internal/executor/coordinator.go`、`types.go`。页面 `WorkflowPanel.tsx`、`AutomaticReview.tsx`、`i18n.ts`。测试 `workflow_hitl_test.go`、`automatic_review_test.go`、`model_run_budget_test.go`。

**接口**　复用 `SmartPauseSignal` 和 `SmartPauseDecision`。将工作流内部完成数据扩展为 `taskResult.pause SmartPauseDecision`，以额外入参传给 `finishWorkflowStep`。保留现有预算原因码 MODEL_RUN_BUDGET_EXCEEDED。新原因沿用 smart_pause.go。项目事件带 runId、stepKey、nextStepKey、reason、观测值与阈值，不写正文。

- [ ] `TestWorkflowSmartPauseIntegration` 与 `TestAutomaticReviewStallBoundary` 先跑 `go test -count=1 ./internal/workbench -run 'TestWorkflowSmartPause|TestAutomaticReview|TestModelRunBudget|TestProjectMaxOutputTokens|TestWorkflowHITL'`。要求普通工作流入口能看到原因。单测直接调用 evaluateSmartPause 不足以验收。
- [ ] 将门禁拒绝与普通执行失败分开。只有门禁真实耗尽可用修复次数时才标 `SMART_PAUSE_REPAIR_FAILED`。默认初次拒绝加两次修复均失败，在原步骤停止，记录最后一轮诊断，没有正式成果。缺会话、手动取消、网络失败分别沿用原语义，不能按错误字符串推断次数。独立限制模板单步重试和 CLI 会话内修复，暂停后不能再自动提交。
- [ ] 使用已有 `readProjectClaimLedger(ctx,tx,projectID)` 在推进事务读取当前账本。出现 refuted 时保留成功结果，进入下一步前提示定位账本，给出作者处理动作。逐步确认与风险同时满足时优先展示具体风险。取消或失败不执行后续步骤。
- [ ] gate-auto 下 7→7→6 表示连续两次停滞或倒退，7→6→7 不触发。独立多轮审稿保留已完成轮次与副本，沿用 no-progress 结束及人工复审入口，记录 SMART_PAUSE_REVIEW_STALLED。不凭项目 ID 暂停无关工作流。存在明确所属工作流时才传入暂停原因。页面区分「已停审」与可续跑的 PAUSED。
- [ ] 核对调用次数和输出上限两种口径。次数继续由 `recordModelDispatch` 在实际派发时原子计数，0 不限。项目 max_output_tokens 约束单次输出，不能拿累计输入、字节数或模型次数代替。对明确设置的单次上限，使用同次实际 `Usage.OutputTokens` 到限信号，标出原因并在后继模型步骤前暂停。未回报时显示「用量未知」，不宣称精确限制。用固定回包覆盖 767、768、769 对上限 768，另测次数仅剩一次时两个任务竞争。原有本地步骤不消耗调用次数。
- [ ] 复跑命令，验证取消优先、重启后停点保持、释放预算后只继续一次。分别提交 `fix(workflow): stop exhausted repairs and refuted claims at the correct step`、`fix(review): expose stalled rounds without advancing revisions`、`fix(workflow): distinguish dispatch limits from actual output usage`。

### A3　核对正文引文并在最终验收后发布 · W3–5 · 7/3/3 人日

**文件**　工作台新增 `workflow_gate.go`、`workflow_gate_test.go`，改 `executor_bridge.go`、`experiment_run.go`、`tasks_run.go`、`tasks_store.go`、`literature_store.go`、`blackboard.go`，复用 `workspace_store.go`。文献模块 `internal/literature/quorum.go` 与 `quorum_test.go`。页面 `LiteraturePanel.tsx`、`WorkflowPanel.tsx`、`i18n.ts`。

**事务契约**　新增工作台内部 `workflowCandidate`，含 `works []literature.Work`、`baseBlackboardSHA string`、`blackboard *ManuscriptBlackboard`、各引文键与行号的检查结果。新增 `taskResult.candidate *workflowCandidate`。由 `(*Store).commitWorkflowCandidate(ctx context.Context, tx *sql.Tx, projectID string, candidate workflowCandidate) error` 在既有完成事务内写入。既有 `RunTaskWithGate` 对外签名保持，工作流路径由私有辅助函数返回本次候选。逐次尝试独立构建，禁止在共享 bridge 上存跨任务候选。

- [ ] 写 `TestWorkflowCitationGateAtomicity`。参照 `internal/executor/executor_e1_e2_test.go` 的假 CLI 走 `Coordinator.RunWithGate → HarvestSandbox → combinedGate`，以 `NewQuorumVerifierWithEndpoints` 连接本机固定文献响应。现有桥接器的 MockRuntime 分支在组合校验前返回，不能单独用该分支证明门禁有效。
- [ ] 先跑 `go test -count=1 ./internal/workbench ./internal/executor ./internal/literature -run 'TestWorkflowCitationGate|TestQuorum|TestV12|TestPaperWorkflow|TestReviewWorkflow'`。基线需捕获两个独立问题，模型说明相符但正文错配仍通过，以及后续拒绝后文献或黑板发生写入。
- [ ] **正文定位。** 新增 `citationOccurrences(markdown string) []citationOccurrence`，输出规范化键或 DOI、原句和起始行号。覆盖中英文句界、单句多键、相同键多次出现、代码围栏与文末书目。以实际正文为准。正式文献沿用三源至少两源和元数据一致性。预印本要求 arXiv 官方加 OpenAlex 或 Semantic Scholar。相同候选每轮仅请求一次元数据，逐句用真实摘要做本地术语筛查。只向书目服务传必要标识，不发送稿件原句。
- [ ] **结果语义。** 单源或明确错配返回键、行号和修复提示。无引用位置、无摘要、跨语言无法判定记「待人工复核」，不可显示「主张已证实」。自动发布所需的新引文未能核实则改标待补或停交。术语重叠只能标「未发现明显错配」。手动 DOI 登记、机器初筛和作者确认分开展示。无作者操作记录时不得打确认标记。
- [ ] **逐轮验收。** 白名单含本轮固定来源、项目中已核验引用和本次有效候选。按引用键查全，不能因近期 120 条的显示上限误拒旧条目。黑板补丁在内存合并，再跑漂移检查与调用方规则。适用稿件从安装目录调用原版 `.agents/skills/manuscript-audit/scripts/check_manuscript.py`，使用原稿路径、`--stage`、`--refs`、`--json` 及适用的账本与黑板快照。适用且缺组件时说明未完成，禁止用模型输出的通过标记代替复验。
- [ ] **一次提交。** `finishTask` 中以 UPDATE RETURNING 的最终状态为准，只有工作流 SUCCEEDED 且候选有效，才在 `finishWorkflowStep` 前执行提交。用 tx 版本的 citation 去重写入、`currentWorkspaceFile` 对照黑板基准、`insertWorkspaceVersion` 和事务内黑板摘要更新。正式产物在此指任务成果，作者另行点击保存到工作区时仍由 `workflow_manuscript.go` 按 expectedArtifactID 生成文件版本，不自动覆盖正在编辑的稿件。不得调用会开启另一事务的保存入口。外部请求及脚本均在事务外。SQLite 回滚只保证正式可见记录一致，未被引用的内容对象沿用原清理机制。
- [ ] **写入冲突。** 黑板基准变化时撤销本次提交，在原任务仍 RUNNING 的条件下另行落失败或暂停状态并提示重审，取消优先。不能只写一行日志留下运行中任务。非工作流入口逐个核对，特别是只读对话和盲审不得旁路写正式文献与术语。运行诊断可保留，需区分「验真候选」与「正式入库」。
- [ ] 比较提交前后任务产物、文献行数、黑板 SHA、工作区版本和事件。覆盖先失败后通过仅保留最终候选、单源、错配、多轮拒绝、脚本拒绝、并发改黑板、末刻取消和重启。复跑定向测试，再跑三个整包。两个缺陷分别提交 `fix(citations): validate actual manuscript sentences against retrieved abstracts` 与 `fix(workflow): publish only the final accepted citations and blackboard changes`。

### A4　统一启动预览和实际授权范围 · W6–8 · 5/4/2 人日

**文件**　工作台 `experiment_http.go`、`experiment_store.go`、`workflow_expanded.go`、`executor_bridge.go`、`turns_http.go`、`turn_workflow.go`、`http.go`。执行器 `internal/executor/types.go`。页面 `WorkflowPanel.tsx`、`CreateProjectForm.tsx`、`Conversation.tsx`、`ConversationWorkflowProposal.tsx`、`workflow.ts`、`i18n.ts`。新增 `execution_preview_test.go`。

**接口**　新增只读 `POST /api/v1/projects/{id}/workflow/preview`，消费实际启动参数，返回 `steps[{key,requiresModel,willPause,reason}], role, model, accessibleItems, promptItems, webSearch, peerEnabled, outputs, previewHash`。hash 固定有效路由、材料与稿件版本、授权和顺序，排除密钥与时间戳。重用原启动端点，增加可选 previewHash。仅将冻结的 ID、范围和摘要写入本轮内部选项，不把授权记录原样拼进模型提示词。

- [ ] 新增 `TestExecutionPreviewMatchesDispatch`。记录首个 CLI 调用前真正的 TaskSpec 和传入的文件清单。基线 `StageProjectContext` 可能在空清单时补入最近的 40 份工作区文件、40 份资料及文献等。先证明仅凭界面选区不能推断完整访问范围。区分磁盘可读和确实放入提示词，未观察到的动态外发不提供精确承诺。
- [ ] 把 A1 的后继与必停规则供预览复用，异常暂停列作条件。显式区分「未指定」与「明确选择为空」。有限范围请求禁止自动扩为整个项目，任务上下文补充、工具可读文件、历史成果节选、联网与同伴模型均应被列明。旧调用沿用原作用域并如实提示。对话选区模式只挂载经确认内容。
- [ ] 预览不创建项目、不入队、不消耗调用次数。已有项目在启动事务内验证同一计划，先查已完成的请求重放。变化时 409 并展示差异，禁止静默扩大。排队后调度前再次核对路由与冻结范围，超出授权则暂停。首次建项即运行复用模板参数和全局路由展示零项目资料预览，保留原子建项能力。对话任务卡在确认前展示等价摘要。
- [ ] 执行 `go test -count=1 ./internal/workbench -run 'TestExecutionPreview|TestCreateProjectStartWorkflow|TestConversationWorkflow|TestV12Copilot|TestWorkflowHITL'`，覆盖零选区、同名换版、切换档案、重放、明确禁用检索、选区外的合成标记不进入限定任务。浏览器核对建项、项目启动与对话三个入口。提交 `feat(workflow): preview approvals and bind execution to the disclosed context`。
