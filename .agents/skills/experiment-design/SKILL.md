---
name: experiment-design
description: >-
  Guides falsification-first experiment planning, market survey design,
  pre-registered analysis plans, and negative-result logging. Use when the user
  wants to define experiment scope, design baselines/ablations, create a survey
  plan, or log experiment runs and findings.
---

# 实验与实证设计工作流（Experiment & Survey Design）

本 Skill 沉淀 Provena 的 `experiment-v2` 与 `market-research-v1` 流程，强调“低成本先证伪、主实验可复现、负结果必留痕”。

## 前置检查（硬依赖）
1. 确认已有研究边界或研究契约（`research/brief.md` 或 `research/contract.md`）；若缺失，先界定研究问题、核心假设与排除边界。

## 执行步骤
1. **界定实验边界（Scope）**：列出核心假设、主要观测指标、数据来源与适用范围，明确排除项与不可控混淆变量。
2. **编制预注册实验计划（Plan · 检查点）**：
   - 参考 [experiment-plan.md](../../../web/src/research-templates/experiment-plan.md)，把每条主张映射到具体实验组、对照组、数据划分、随机种子、指标口径与通过标准。
   - **强制分层排序**：① 低成本最小可证伪检验（MVP Test）→ ② 强基线对照 → ③ 主实验 → ④ 消融与边界/灵敏度检验。
   - 预先写明异常值/缺失值处理策略及 **Kill Criteria（暂停或转向阈值）**。
   - 市场调查类任务需补充样本量计算依据、问卷跳题逻辑与编码表。
   - **在此暂停，等待研究者确认实验计划与评价指标口径。**
3. **生成执行验收清单与日志骨架（可选）**：生成执行前检查项与 `research/experiment-log.md`（参考 [experiment-log.md](../../../web/src/research-templates/experiment-log.md)）。
4. **沉淀发现与负结果**：
   - 有效观测写入 `research/findings.md`（参考 [findings.md](../../../web/src/research-templates/findings.md)），记录原始产物路径、版本与替代解释；
   - 被证伪或表现不如基线的方案写入 `research/negative-results.md`（参考 [negative-results.md](../../../web/src/research-templates/negative-results.md)）。

## 验收标准
- 所有尚未运行的实验均明确标记为「待执行」，绝不伪造预估结果；
- 每项实验均明确对应所检验的 Claim ID 与失败后的判断路径。
