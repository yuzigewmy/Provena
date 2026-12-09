---
name: section-drafting
description: >-
  Guides controlled section-by-section academic manuscript drafting from an
  approved outline and claim ledger, with per-section budgets, heading-level
  guards, and final assembly. Use when drafting long papers, theses, proposals,
  or course reports incrementally without context drift.
---

# 分节受控起草与汇编工作流（Section Drafting）

本 Skill 沉淀 Provena 的分节写作引擎（[workflow_proposal_sections.go](../../../internal/workbench/workflow_proposal_sections.go) 与 [workflow_course.go](../../../internal/workbench/workflow_course.go)），避免一次性生成万字长文导致的前后矛盾、字数失衡与证据脱落。

## 前置检查（硬依赖）
1. 必须已有经研究者确认的大纲或章表计划（`paper/chapter-table-plan.md`）。
2. 如项目存在 `research/claim-ledger.md`，先核对各章节挂接的 Claim ID。

## 执行步骤
1. **锁定大纲与篇幅预算（检查点）**：
   - 列出所有一级分节（正文内用 `##` 二级标题，分节内部小标题严格从 `###` 三级开始）；
   - 为每节分配目标字数占比、核心问题、绑定证据与对应图表。
   - **在此暂停，确认分节顺序与篇幅预算后再起草。**
2. **逐节受控写作**：
   - 每写一节时，仅携带「总大纲 + 已完成前序章节的 600 字摘要节选 + 本节挂接证据/文献键」，防止上下文膨胀。
   - 已有数据必须写明出处与适用范围；未补齐的数据或引用中文标 `待补`、英文标 `TODO`。
   - 只使用清单中已核验的 `[@ref-…]` 引用键。
3. **跨节衔接与汇编成稿**：
   - 按顺序拼接完整稿件，使用一级 `# 题名` 置首；
   - 检查术语一致性、符号表一致性以及图表编号连续性；
   - 整理文末参考文献，确保与正文引用键一一对应。
4. **交付前校验**：运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py) 执行终稿确定性检查。

## 验收标准
- 无跳级标题（如 `#` 直接跳到 `###`）；
- 各节篇幅与目标占比无严重偏离；
- 汇编稿包含「摘要、引言、方法/证据、分析、结论、局限、参考文献」及按需披露的「AI 使用披露」。
