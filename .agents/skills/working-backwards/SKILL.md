---
name: working-backwards
description: >-
  Guides working-backwards research planning by drafting a target abstract,
  narrative arc, and dummy figures/tables before running full experiments.
  Use early in a project to align narrative, required tables/figures, and
  minimal evidence needs before heavy execution.
---

# 倒推式写作骨架工作流（Working Backwards）

本 Skill 把 Provena 的 [paper-narrative.md](../../../web/src/research-templates/paper-narrative.md) 与 [chapter-table-plan.md](../../../web/src/research-templates/chapter-table-plan.md) 前移到项目早期，用“终稿需要的核心图表与主张”倒推最小必要实验集，避免做完实验才发现缺关键对照。

## 执行步骤
1. **起草目标摘要（Target Abstract）**：用 150–250 字写出预期论文摘要，把所有尚未取得的数值全部用 `[待补: 指标/对照]` 标出。
2. **搭建证据叙事弧（Narrative Arc）**：写入 `paper/narrative.md`，按「问题起点 → 核心主张 → 关键检验 → 适用边界与局限」四段排布逻辑链。
3. **设计 3–5 张核心空白图表（Dummy Figures & Tables）**：
   - 写入 `paper/chapter-table-plan.md`；
   - 为每张图/表明确写出：编号、**读者应从中读出的唯一结论**、横纵轴/列定义、所需数据版本与核对项。
4. **倒推最小实验清单（检查点）**：
   - 将空白图表映射到最小实验任务，标出哪些实验直接支撑核心图、哪些属于可砍掉的冗余实验；
   - **在此暂停，由研究者拍板核心洞见与图表取舍（人类品味检查点）。**

## 验收标准
- 每一张规划图表都对应一条明确的研究主张；
- 不再为“看起来全面”而增加无主张支撑的装饰性实验。
