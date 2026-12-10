---
name: section-drafting
description: >-
  Guides controlled section-by-section academic manuscript drafting from an
  approved outline and claim ledger, with per-section budgets, heading-level
  guards, shared blackboard symbol locking, and final assembly.
---

# 分节受控起草与汇编工作流（Section Drafting）

本 Skill 沉淀 Provena 的分节写作引擎（[workflow_proposal_sections.go](../../../internal/workbench/workflow_proposal_sections.go) 与 [workflow_course.go](../../../internal/workbench/workflow_course.go)），并融合 `PaperOrchestra` 全稿共享黑板机制，杜绝长文分节撰写时的符号漂移、指标打架与字数失衡。

## 前置检查（硬依赖）
1. 必须已有经研究者确认的大纲或章表计划（`paper/chapter-table-plan.md`），且每组实验均已明确论证职责。
2. 如项目存在 `research/claim-ledger.md`，核对各章节挂接的 Claim ID。
3. 如沙箱存在 `.provena/MANUSCRIPT_BLACKBOARD.json`，先读取其中的 `notation_table`（数学符号）、`locked_terms`（标准术语）与 `canonical_metrics`（权威实验指标）。

## 执行步骤
1. **锁定大纲、符号与篇幅预算（检查点）**：
   - 列出所有一级分节（正文用 `##` 二级标题，分节内部小标题严格从 `###` 三级开始）；
   - 为每节分配目标字数占比、论证角色、绑定 Claim ID 与对应图表；
   - **在此暂停，确认分节顺序与篇幅预算后再起草。**
2. **逐节受控写作（防漂移 + 反防御叙事）**：
   - 每节仅携带「总大纲 + 全稿黑板快照 + 前序章节 600 字摘要 + 本节挂接证据/文献键」，防止上下文膨胀；
   - 严格沿用黑板中已注册符号（例如已锁定 $G=(V,E)$ 则全文禁止混写为 $(\mathcal{N},\mathcal{L})$）；本节新引入的全局符号或术语写入 `out/blackboard-patch.json` 供门禁校验合入；
   - 已有数据必须与 `canonical_metrics` 及原始实验产物保留相同小数位与统计口径；缺失数据中文标 `待补`、英文标 `TODO`；
   - 若 `materials/reference-style/` 提供目标期刊标杆样文，对齐其段落长度与图表引用节奏，同时保持锁证据「去 AI 味」。
3. **跨节衔接与汇编成稿**：
   - 按顺序拼接完整稿件，使用一级 `# 题名` 置首；
   - 检查术语一致性、符号表一致性、图表编号连续性及引文键一一对应。
4. **交付前确定性自检**：运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py)（传入 `--blackboard .provena/MANUSCRIPT_BLACKBOARD.json` 与 `--ledger workspace/research/claim-ledger.md`）确认终稿零 `error`。

## 验收标准
- 无跳级标题（如 `#` 直接跳到 `###`）；
- 无全稿黑板符号冲突、术语变体冲突或核心指标数值漂移；
- 汇编稿包含「摘要、引言、方法/证据、分析、结论、局限、参考文献」及按需披露的「AI 使用披露」。
