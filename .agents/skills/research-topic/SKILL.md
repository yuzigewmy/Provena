---
name: research-topic
description: >-
  Guides research topic brainstorming, literature-grounded shortlisting,
  red-team pre-mortem, and research contract drafting. Use when the user wants
  to discover, evaluate, compare, or lock down a research topic or scope.
---

# 研究选题与契约工作流（Research Topic）

本 Skill 沉淀 Provena 的 `topic-v1` 与 `full-research-v1` 前置阶段，并融合红队证伪预演，确保在投入实验和写作前先锁定高价值、可证伪的研究边界。

## 前置检查（硬依赖）
1. 盘点当前项目目录或工作区中已有的文献清单、需求说明与研究简报（`research/brief.md`）。
2. 若无已核验文献，明确提示「以下新颖性评估仅基于当前输入，待接入文献库复核」，禁止编造引用。

## 执行步骤
1. **固定本轮来源**：整理已确认的文献与原始材料清单，记录来源路径或引用键 `[@ref-…]`。
2. **构想发散（Brainstorm）**：结合背景材料生成 5–8 个带编号的候选方向，写入或更新 `research/candidates.md`（参考模板 [candidates.md](../../../web/src/research-templates/candidates.md)）。
3. **筛选与红队预演（Shortlist & Pre-mortem）**：
   - 筛选 3–5 个最值得深入的候选方向，从**与已知方法差异、新颖性初步判断（0–10）、关键风险、预计投入、证据键**五个维度对比。
   - 对每个入围方向强制写出 **1 条致命证伪条件（Kill Criterion）** 与 **最小可证伪实验（MVP Test）**。
4. **人类检查点（选题拍板）**：**在此暂停**，列出推荐方向及理由，由研究者确认最终选题与核心假设。
5. **签署研究契约（Contract）**：根据确认结果生成 `research/contract.md`（参考 [contract.md](../../../web/src/research-templates/contract.md)）及 `research/red-team-premortem.md`（参考 [red-team-premortem.md](../../../web/src/research-templates/red-team-premortem.md)），明确纳入/排除范围、交付标准与止损阈值。

## 验收标准
- 已生成可核验的候选对比表与研究契约；
- 每项主张均标明依赖证据或 `待补` 条件；
- 至少包含 1 个可执行的最小证伪检验与明确退出条件。
