---
name: lit-synthesis
description: >-
  Guides evidence-grounded literature review synthesis from verified sources
  through theme clustering, critique matrix, and manuscript drafting. Use when
  the user wants to organize papers, synthesize a literature review, or map
  research gaps from verified citations.
---

# 文献综述与批判矩阵工作流（Literature Synthesis）

本 Skill 沉淀 Provena 的 `literature-v1` 流程，并强化批判性卡片与跨流派对比，避免写成“谁做了什么”的流水账。

## 前置检查（硬依赖）
1. 先固定本轮已核验的文献列表（DOI、元数据、BibTeX 或工作区摘录）。
2. 严禁引入清单之外的虚构引用；需要补充的文献流派必须显式标为 `待补` 并给出检索关键词。

## 执行步骤
1. **固定来源与批判维度**：抽取每篇文献的「核心问题 / 方法设定 / 数据与边界 / 主要结论 / 方法局限」，形成结构化对比表。
2. **主题聚类与争议提炼（检查点）**：
   - 按**研究问题、方法范式或核心争议**而非时间顺序划分主题；
   - 提炼各流派之间的共识、分歧点以及尚未解决的具体研究缺口；
   - **在此暂停，等待研究者确认主题结构与纳入文献范围**。
3. **撰写综述稿件**：
   - 使用一级标题写题名，二级标题组织各主题；
   - 每个判断必须绑定 `[@ref-…]` 引用键，明确对比证据强弱与适用前提；
   - 文末整理与正文完全一一对应的参考文献列表，并单列「局限与待补文献」。
4. **确定性核验**：运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py) 检查引用键一致性、标题层级与残留 `待补`。

## 验收标准
- 正文不存在未登记引用键；
- 每个主题小节均包含至少 1 处方法/证据横向比较与局限评述，而非单篇摘要堆砌。
