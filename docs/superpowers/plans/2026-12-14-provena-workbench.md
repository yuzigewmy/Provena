# Provena 连续研究工作台与导师交付 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让首次用户找到入口、回访用户定位未完的句子，作者可选取同一版稿件完成审阅交付。

**Architecture:** 保留当前 Workbench、ProjectDetails、稿件编辑器和 ZIP 打包器。新增少量页面目标、只读投影和一个显式开启的打包预设。

**Tech Stack:** Go、SQLite、React 19、TypeScript、Vite 8，沿用仓库锁定版本。

**Spec:** [研发方案与版本决策书](2026-12-14-provena-roadmap.md) 第 1–8 节，基线 `df982e5`。

## Global Constraints

- 使用现有构建工具，核对基线为 Go 1.27.4、Node 24.20.0、pnpm 10.34.9。不引入依赖，不做无关重构，保留项目隔离、幂等、旧 API、双语和键盘操作。
- 下列测试、扩展字段和函数为拟议实现。每项先看到预期失败，再复跑同一用例。涉及网页时均执行 `pnpm --dir web run typecheck` 和 `pnpm --dir web run build`，并在临时工作区完成列出的浏览器验收。回归记录归入 `docs/acceptance.md`。
- 每个独立缺陷单独英文提交，测试与对应改动一起交付。文末各任务的英文短句为建议的提交主题，正文列明场景、行为和验证。本文使用仓库相对路径，文件组的共同目录在组首注明。
- 页面组为 `web/src/`，工作台组为 `internal/workbench/`。下文 P 代表 `/api/v1/projects/{id}`。现有项目、模板和通知深链继续工作。
- 依赖 [E1–E3](2026-12-14-provena-evidence.md) 的版本与复核语义、[R1–R3](2026-12-14-provena-readiness.md) 的模型状态、[A1–A4](2026-12-14-provena-automation.md) 的实际停点和发送预览。

## Review Focus

1. 用户只有普通调查表，不能被带入强制 baseline 和 variant 两列的配对任务。U1。
2. 旧通知、浏览器后退、回访推荐与脏草稿同时存在时，不得覆盖草稿。U2。
3. 证据原句重复、来源已更新、历史稿件行号过期时，不能跳到貌似相同的当前句。U2。
4. 多轮评审中两个轮次出现相同工单序号，不能据此修改另一版正文。U3。
5. 导师包勾选后又生成新版本、出现同名文件和超限原件，不能替换用户指定内容。U4。

---


### U1　任务入口和可跳过的本机示例 · W6–8 · 3/6/2 人日

**文件**　页面 `App.tsx`、`CreateProjectForm.tsx`、`ProjectTemplatePicker.tsx`、`ProjectDetails.tsx`、`TaskPanel.tsx`、`WorkspacePanel.tsx`、`i18n.ts`、`styles.css`，新增 `ResearchStart.tsx`。工作台增加 `research_example_test.go`，复用 `project_templates_test.go` 与 `experiment_comparison_test.go` 的实际接口辅助函数。

**接口**　仅扩展浏览器内的 `CreateProjectLaunchOptions`，新增 `intent?: 'manuscript' | 'comparison' | 'survey' | 'topic' | 'example'`。服务端继续使用原模板 ID 和 startMode。选定入口只是预填，建项仍由用户发起。

| 入口 | 预选模板 | 首个可操作位置 |
|---|---|---|
| 有初稿 | paper | 仅保存后打开「稿件与排版」的导入操作。转换并保存后可直接运行详细检查 |
| 有数据 · 配对 CSV | experiment | 工作区导入含 baseline / variant 的 CSV，打开配对任务选择器 |
| 有数据 · 普通问卷表 | market_research | 上传项目资料后进入问卷分析，选择已上传版本。不能要求先填写互动问卷 |
| 只有方向 | topic | 录入研究问题和已有资料，未连接模型仍可保存 |
| 试用示例 | paper | 单独的「示例 · 校园绿地」项目，使用 E1 的三行数据和第 5 行故意错误的文稿 |

- [ ] 新增 `TestResearchExampleLocalJourney`，用临时工作库和无模型 Handler，从空库调用建项、保存两个文件、提议/确认配对任务、关联原句和检查接口。断言方案均值 12，命中第 5 行，模型调用为 0。旧浏览器基线缺少手头材料入口，记录当前所需操作与完成时间。
- [ ] 主页主体优先给三个任务入口和一个示例，原分类、搜索、完整模板、对话草拟、归档导入与赛事选择保持可达。切换入口不清除已填名称和目标。有已有项目时提供最近工作快捷入口，明确点击「新建项目」仍显示创建页。
- [ ] 示例只在用户明确选择后新建。复用 `createProject`、`saveText`、`proposeTask` 和原确认按钮。提议显示输入版本，用户确认后走真实本机计算。预选结果和原句，用户绑定后执行检查。复用同一建项 requestId 重试，已有步骤以当前项目和文件版本为准，不覆盖用户改过的样例。演示项目在试点登记中排除。
- [ ] 执行 `go test -count=1 ./internal/workbench -run 'TestResearchExample|TestProjectTemplateCatalog|TestTemplatesExpansion|TestExperimentComparison'`。浏览器无账号完成示例，逐个核对四条真实入口、21 个模板仍可访问和原 ZIP 导入。提交 `feat(onboarding): start from manuscripts, datasets or a local comparison example`。

### U2　总览只推荐一个下一步 · W6–8 · 3/4/2 人日

**文件**　工作台 `project_memory.go`、`evidence_review.go`，新增 `project_next_action_test.go`。页面 `App.tsx`、`ProjectDetails.tsx`、`ProjectMemorySummary.tsx`、`WorkspacePanel.tsx`、`projects.ts`、`i18n.ts`。

**接口**　`GET P/memory-summary` 增加可选 `nextAction`。返回 `kind: 'workflow' | 'reviewEvidence' | 'resumeFile' | 'start'`，按类别附 `runId, versionId, path, sourceLinkId, line, reason`。增加 `(*Store).nextProjectAction(ctx context.Context, tx *sql.Tx, projectID string) (projectNextAction, error)`，使用 memory-summary 同一只读事务和 E2 的 tx 查询，避免按文件发 HTTP 请求。只读取目标所需字段。

- [ ] 写 `TestProjectNextActionPriority`。同一项目同时有待确认、待复核和最近稿件时返回工作流。确认后返回待复核。最近一次换版在中间保存过空行，仍定位更新后原句。跨项目相同路径及归档项目不能产生可写动作。先跑 `go test -count=1 ./internal/workbench -run 'TestProjectNextAction|TestProjectMemory|TestEvidenceReview'`，确认缺少目标。
- [ ] 优先级定为待人工决策的工作流 → 证据需重看 → 恢复编辑 → 开始新任务。多个证据项按最新主稿、最早未处理项排序。工作流只导航到正确 runId，不执行「继续」。不以已读通知数或缺证据文件数推算未核对数字。方法论文档按模板或项目已实际建立的文件展示，完整清单仍可展开。
- [ ] 最近编辑位置由浏览器按项目保存 versionId 和行号，首次或记录无效时回到最近保存的正文。打开顺序为显式通知/URL → 本次建项目的 → 提示用户继续上次任务 → 原有模板默认页。总览顶部始终可见一个主操作，原记忆、任务和事件仍能展开。每次回到总览刷新一次，合并同一次进入引起的重复加载。
- [ ] 给工作区增加 `reviewTarget?: { versionId: string; sourceLinkId?: string; line?: number }`。点击时重新读版本。旧版只读，变更或歧义时先打开复核列表，不沿用旧行号。已有未保存稿件按原编辑器切换流程处理，取消后仍能继续输入。检查浏览器前进、后退和两个标签页。
- [ ] 复跑测试与页面验证。进入总览和通知不应触发模型请求，验证回到准确选区所需时间。提交 `feat(overview): surface the next decision and resume its exact project version`。

### U3　按选区和工单进入协作 · W9–10 · 2/5/2 人日

**文件**　工作台 `revision_tickets.go`、`executor_http.go`、`automatic_review_run.go`、`manuscript_review_run.go`，新增 `revision_tickets_test.go`。页面 `ExecutorProjectPanel.tsx`、`executorApi.ts`、`Conversation.tsx`、`ProjectDetails.tsx`、`WorkspacePanel.tsx`、`ReviewFindingEdit.tsx`、`ExperimentReportHandoff.tsx`、`i18n.ts`。

**接口**　沿用 `GET P/revision-tickets?reviewRunId=…`、`ticketId`、`findingNumber` 和已有复查操作。前端新增 `type ResearchContext = { kind: 'file' | 'pdf' | 'result' | 'ticket'; versionId?: string; taskId?: string; ticketId?: string; reviewRunId?: string }`，只做导航和预填。发送仍经选区、引用和 A4 的范围确认。

- [ ] 写 `TestRevisionTicketTargets`。两个轮次有同一 findingNumber、旧版引用、相同句子或重复工单时不得跳错位置。只核对项目、评审轮次、原文与行号能唯一对应的选区，缺少可靠版本来源时只允许打开原评审和人工定位。先跑 `go test -count=1 ./internal/workbench -run 'TestRevisionTicket|TestV12Revision|TestAutomaticReview|TestManuscriptReview'`。
- [ ] 选中稿件时提供核对论点与局部修改，PDF 选区提供提取方法与适用范围，实验结果提供「关联到原句」，投稿前提供检查缺项。只预填当前对象，面板切换不自动发送。对话沿用既有每类最多 4 个选区限制。无模型时保留本地操作。
- [ ] 将工单按 `prose_only`、`rerun_experiment`、`update_contract_ledger` 分别导向选区修改、补实验、收缩主张。展示 open、blocked、verified 的真实状态。成功跳转或生成改稿建议均不能自行把工单标为 verified。旧表未存精确轮次时，由对应评审记录唯一反查，不能按编号猜测。
- [ ] 复跑测试。浏览器确认改表述路径不改数据，补实验必须经用户确认，取消发送或修改后正文保持原样，过期引用提示重新选择。提交 `feat(review): route contextual actions to the originating evidence and revision`。

### U4　导师审阅包 · W9–10 · 5/5/3 人日

**文件**　工作台改 `workspace_bundle.go`、`workspace_http.go`，复用 `project_artifacts.go` 与 E2 查询，补 `workspace_bundle_test.go`。页面改 `ProjectArtifacts.tsx`、`WorkspaceBundle.tsx`、`workspace.ts`、`WorkspacePanel.tsx`、`i18n.ts`。无需新导出服务。

**接口**　新增只读 `POST P/files/bundle/preview`。输入 `{preset:"advisor",mainVersionId,items:[{kind,id}],includeReviewSummary}`。返回 `{files,warnings,totalBytes,reviewSummary,previewHash}`。预览与实际打包按相同逻辑解析文件。原 `POST P/files/bundle` 兼容原 versionIds 或 items 两种格式。导师预设提交时只收 items 和上述预设字段，附 previewHash 与 `deliveryMode: "review" | "discussion"`。不改变原始手选包。

- [ ] 新增 `TestAdvisorBundlePinnedManifest` 与 `TestAdvisorBundleDisclosure`。准备同名旧稿和新稿、不同项目同名图片、未勾选原始问卷及一项未完成复核。先运行 `go test -count=1 ./internal/workbench -run 'TestAdvisorBundle|TestWorkspaceBundle|TestProjectArtifacts'`，旧版缺少预览与审阅字段。
- [ ] 从当前已保存的主稿开始。用户选定主稿后仅预选该版本，列出与正文明确关联的图表、结果和问题摘要供勾选。默认不勾选历史稿、原始问卷、原始 CSV、模型轨迹和未选材料。无法对应唯一文件版本时只给缺项提示。引用路径无法解析时不猜同名附件。
- [ ] 后端按现有 `workspaceBundleSource` 与项目 ID 查出每个选定 ID，主稿在 items 中恰好一次。保留不超过 24 项原件、合计 32 MiB 的上限。仅在预设下扩展 manifest.json，写入主稿版本、选定条目摘要、用途与用户同意附带的未决项摘要。摘要仅含选定项的行号、问题类别、来源版本短标识和作者选定的结果值，预览可见，不带正文片段、私有绝对路径、运行日志或凭据。说明所选文件本身需作者审阅。
- [ ] 预览摘要绑定主稿、所选清单、复核状态和版本变化。摘要失配返回 409 并更新预览，不能改选新版。存在旧主稿、缺图、未解决差异或未复核项时仅允许用户显式选择讨论稿。确认后按原始固定 ID 读取并校验摘要。超限、缺失和跨项目 ID 沿用原错误语义，不部分打包。
- [ ] 解压后逐项比较文件名、SHA-256、主稿版本、实际条目和清单，检查合成敏感标记未出现在包内。覆盖 24/25 项、32 MiB/多 1 字节、同名乱序、预览后换版、未勾选摘要及旧请求兼容。复跑测试。提交 `feat(delivery): preview and export a version-pinned advisor review bundle`。
