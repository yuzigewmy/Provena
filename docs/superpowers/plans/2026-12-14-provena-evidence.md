# Provena 稿件证据复核 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让用户区分本版核对范围、旧版遗留问题和来源变化，所有正式关联均经作者确认。

**Architecture:** 复用版本、配对任务、关联表与详细检查。E1 只读，E2 在同一事务写新链接及复核决定，E3 复用配对任务队列重算。

**Tech Stack:** Go、SQLite、React 19、TypeScript、Vite 8，沿用仓库锁定版本。

**Spec:** [研发方案与版本决策书](2026-12-14-provena-roadmap.md) 第 1–8 节，基线 `df982e5`。

## Global Constraints

- 使用现有构建工具，核对基线为 Go 1.27.4、Node 24.20.0、pnpm 10.34.9。不引入依赖，不做无关重构，保留项目隔离、幂等、旧 API、双语和键盘操作。
- 下列测试、扩展字段和函数为拟议实现。每项先看到预期失败，再复跑同一用例。涉及网页时均执行 `pnpm --dir web run typecheck` 和 `pnpm --dir web run build`，并在临时工作区完成列出的浏览器验收。回归记录归入 `docs/acceptance.md`。
- 每个独立缺陷单独英文提交，测试与对应改动一起交付。文末各任务的英文短句为建议的提交主题，正文列明场景、行为和验证。本文使用仓库相对路径，文件组的共同目录在组首注明。
- Go 文件组指 `internal/workbench/`，页面文件组指 `web/src/`。以下 V 表示 `/api/v1/projects/{id}/files/versions/{versionId}`。
- 不改变原有 SHA-256、5 MiB 文本、每版最多 100 条配对链接和 UTF-8 字节区间约束。所有比对使用已有高精度数值逻辑。

## Review Focus

1. 连续保存两次，中间版未关联，旧问题仍能找到。E1、E2。
2. 只改标题、内容回滚到相同摘要，核对状态仍按版本区分。E1。
3. 同句出现两次、跨中文与 emoji 的选区或句子被删，必须由人重新定位。E2。
4. 双标签同时确认、确认时新稿已保存、工作区恢复后重复请求，均不能写出重复关联。E2。
5. CSV 第二次换版时，先前计算保留来源但不能被标成针对最新版。E3。

---


## 共同样例和判定口径

在空项目创建 `paper/main.md`，第 1 行「# 校园绿地使用行为研究」，第 3 行「## 结果」，第 5 行「干预后周访问次数均值为 15 次。」。空行保留。保存 `data/visits.csv`，表头 `baseline,variant`，数据为 (10,12)、(8,11)、(12,13)。本机配对任务完成后将原句关联到 `variantMean`。预期基线 10、方案 12、平均差 2。新版 CSV 把方案列换成 11、14、14，均值 13。

四类量分别展示。当前版本有效的配对链接数、参与数字比对的链接数、数值不符数、历史待复核数。无数值的定性选区只算已关联。一个选区含多个不同数字时，保留现有检查提示并显示「多数字需人工确认」。未核对不能显示为通过，人工确认关联也不等于数值一致。PDF、DOI 和主张账本独立计数。

### E1　换版后显示核对范围 · W1–2 · 4/3/2 人日

**文件**　Go 改 `paper_check.go`、`manuscript_evidence.go`、`task_manuscript_check.go`、`experiment_run.go`，新增 `evidence_review.go`、`evidence_review_test.go`。页面改 `ManuscriptCheckPanel.tsx`、`WorkspacePanel.tsx`、`ManuscriptEvidence.tsx`、`i18n.ts`。已有回归见 `manuscript_evidence_test.go`、`wave4c_test.go`。

**接口**　沿用 `POST V/check`。保留 `diagnostics` 和 `summary`。增加可选 `evidenceReview`，字段为 `linked, compared, mismatched, pendingCount, sourceChangedCount, items`。项目、版本和当前链接是输入，输出由 `(*Store).evidenceReview(ctx context.Context, projectID, versionID string) (evidenceReviewSummary, error)` 构建。每个候选返回 `sourceLinkId, sourceVersionId, sourcePath, inputVersionId, taskId, metric, value, text, match, sourceChanged`。唯一命中时另返 `startByte, endByte, line`。值用字符串，字节区间为左闭右开。

- [ ] 新增 `TestEvidenceReviewScope`，通过现有 HTTP 接口跑样例。断言第一版 `linked=1, compared=1, mismatched=1`，诊断为 `evidence_number_mismatch` 且行号 5。标题「研究」换成「调查」保存，断言 `linked=0, compared=0, pendingCount=1`。再保存空行仍提示 1 条。旧版依旧有原链接，新版 GET comparison-links 为空。
- [ ] 运行 `go test -count=1 ./internal/workbench -run 'TestEvidenceReviewScope|TestManuscriptEvidence|TestWave4CPaperCheck'`。新增断言因缺范围字段失败，历史隔离用例须通过。
- [ ] E1 的只读比较基线取同项目同路径、ordinal 小于目标版的最近一个有配对链接的版本，标为「最近关联版」。按原任务、指标和唯一命中的选区与本版已建链接对照。找不到、改写或重复时仅提示，由作者核对。未关联的连续保存不应清空提醒。E2 上线后由决定记录取代这个临时基线，支持跨多版部分处理。
- [ ] 复用 `listManuscriptComparisonLinks`、`evidenceTokenMatchesMetric`、`evidenceLinkLine`。把每个链接的实际对比结果供诊断和统计共享，避免扫描所有未关联数字推算准确率。标题、版本、路径和旧版摘要均不能替代 versionId。报告和候选基于同一份已保存内容。后台 `runManuscriptCheck` 和工作流结构报告写明「仅结构检查」，给出进入详细检查的操作。
- [ ] 检查卡顶部示例文案为「本版已比对 0 项，最近关联版有 1 项待复核」。能打开旧版原句和来源。有草稿时标明作用于已保存版。版本 ID 变化即使摘要相同也标旧报告已过期。新关联成功后失效并重新运行原阶段检查，保留既有诊断行号跳转。
- [ ] 复跑上面命令，补无来源 32%、多数字、同摘要新版本与两个项目同名文件。浏览器分别改标题与把 15 改为 12，确认两种操作都提示尚未复核。提交 `fix(evidence): surface unreviewed comparison links after manuscript edits`。

### E2　作者确认、版本冲突与历史决定 · W3–5 · 6/4/2 人日

**文件**　Go 改 E1 的文件及 `store.go`、`workspace_http.go`、`workspace_store.go`、`project_events.go`、`project_delete_archive.go`。增加 `evidence_review_store.go`、`evidence_review_store_test.go`，补 `backup_test.go`、`project_archive_delete_test.go`。页面新增 `EvidenceReview.tsx`，接入 `workspace.ts`、`ManuscriptCheckPanel.tsx` 和 `WorkspacePanel.tsx`。

**存储决策**　仅新增表 `manuscript_evidence_reviews`。因为要区分「作者明确排除」与「从未处理」，只靠现有关联表无法还原操作。旧版链接不改写。迁移函数 `migrateEvidenceReviews(tx *sql.Tx) error` 置于 v73 之后，与 `workspaceSchemaVersion` 同步更新，不扫描重写历史稿件。

| 字段 | 约束和用途 |
|---|---|
| project_id, request_id, request_hash | 文本，项目内请求唯一。摘要基于解析后的请求字段，识别同号异参 |
| source_link_id, target_version_id | 原链接和用户当前操作的稿件版本，分别引用链接与文件版本。业务唯一键为项目、原链接、目标版、观测到的来源版 |
| observed_input_version_id | 操作时最新的 CSV 版本，关联目标任务使用的版本单独由链接给出 |
| action, result_link_id, reason, created_at | 操作为 rebind、dismiss 或 keep_original。排除和保留旧口径必填理由，排除时无结果链接。时间沿用 createdAtLayout |

**接口**　新增 `POST V/evidence-reviews`，方法 `(*Store).applyEvidenceReview(ctx context.Context, projectID, versionID string, input evidenceReviewInput) (evidenceReviewReceipt, bool, error)`。请求含 `requestId, sourceLinkId, observedInputVersionId, action, reason`，重新绑定另给 `taskId, metric, startByte, endByte`。回执含 `requestId, action, targetVersionId, sourceLinkId, resultLinkId, observedInputVersionId`。E2 先支持 rebind 与 dismiss，E3 开启 keep_original。首次 201，等价重放 200，冲突 409，跨项目 404，语义无效 422。

- [ ] 写 `TestEvidenceReviewDecision` 与 `TestEvidenceReviewMigration`。对未改原句、正文改 12、重复两次、删除、中文与 emoji、两标签互斥操作逐一断言。先运行 `go test -count=1 ./internal/workbench -run 'TestEvidenceReview|TestWorkspaceBackup|TestProjectDelete|TestDeleteWorkspace'`，应看到接口和 v74 迁移缺失。
- [ ] 在一次读快照内，按项目和稿件路径选目标版之前的所有关联。剔除截至目标版已被决定替换或排除的旧链接。新链接在下次换版时独立进入待复核。未处理项跨保存保留。旧库已有本版等价绑定时按 E1 的唯一匹配规则显示已关联。无法确认历史关系时列为待复核，不自动合并。按原链接 ordinal 倒序稳定分页，每页 25，`pendingCount` 为全量。增量页用 `GET V/evidence-reviews?before={linkOrdinal}`，返回同一结构与 `nextBefore`，游标值取本页最后一条的 ordinal。
- [ ] 原文按 UTF-8 完整字面量搜索，唯一出现时给出候选和相邻上下文，仍需点击确认。零处或多处命中，展示新旧原文，要求手选或排除。禁止自动改数字、用模糊相似度认定语义不变。保留原有位置选择和点击行号行为。
- [ ] 写事务内先处理同号重放，再读项目、原链接、目标文件、CSV 当前版本与已处理情况。新操作只允许同项目同稿件路径的当前版。把 `createManuscriptEvidence` 内部链接写入复用于同一 tx。校验选区、指标、来源和 100 条上限，写链接、决定和 `evidence.reviewed` 项目事件后一起提交。事件只含复核动作和版本、链接标识，不含原文或理由全文。不得嵌套 BeginTx。同号异参、旧标签页和并发相反决定返回 409，页面保留草稿并刷新候选。重新绑定后再跑一次详细检查。确认 15 仍报数值不符是正确结果。
- [ ] 文件和项目删除前先处理引用这些版本、原链接或结果链接的决定，沿用现有删除限制。验证 v73 升级、反复打开、整库备份异目录恢复、文件删除和项目删除。单项目归档导入明确列出未迁移的配对任务及复核历史，不能捏造已核对记录。
- [ ] 复跑同组测试，另验 101 条跨版待办分页、恢复同摘要版本、旧版只读、点击两次的链接与事件各 1 条。提交 `feat(evidence): record version-scoped review decisions and preserve prior links`。

### E3　数据换版重算和保留原口径 · W6–8 · 5/3/2 人日

**文件**　沿用 E2 存储和面板。Go 核对 `experiment_comparison.go`、`tasks_store.go`、`project_memory.go`，测试放 `evidence_review_store_test.go`。页面改 `TaskPanel.tsx`、`ProjectDetails.tsx`、`EvidenceReview.tsx`、`WorkspacePanel.tsx`。

**接口**　`type ComparisonReviewTarget = { manuscriptVersionId: string; sourceLinkId: string; inputVersionId: string; metric: 'baselineMean' | 'variantMean' | 'meanDifference' }`。通过现有项目级组件状态和真实任务 ID 传递。复用任务提议、人工确认、完成结果和 E2 接口，无第二套计算。

- [ ] `TestEvidenceReviewSourceChange` 固定旧结果 12、新结果 13。先运行 `go test -count=1 ./internal/workbench -run 'TestEvidenceReview|TestProjectMemory|TestManuscriptEvidence'`，确认旧实现无法区分选择保留与待重算。
- [ ] 同一稿件版本的 CSV 也会换版。检测当前和历史链接的 `sourceChanged`，按原链接和最新 CSV 版本生成待办，复用 E2 决定。同稿重算时允许目标版本与原稿相同。重绑后只让新链接参与当前有效数值核对，原链接留作历史。排除不删除原始记录。为同一历史链接再次换表时只重开仍有效或保留原版的来源决定，已被新链接替代者不复活。
- [ ] 「用新版重算」打开预填任务，来源是最新不可变 versionId，用户确认后才执行。成功后对照原句、12 和 13。确认引用新版时检查任务的实际输入版本及同一数据路径，写新链接。选择保留原版则写明理由，继续按 12 核对，显示「采用历史来源」。两种操作都不覆盖旧任务，文件再次换版时重新提示。
- [ ] 复跑测试及浏览器。验证重算失败、取消、重算途中第三次换表、改稿后返回、同一行有两个指标。陈旧确认返回 409。回到项目仍能从未决项或已完成任务继续。提交 `feat(evidence): compare reruns against pinned sources and record author choices`。
