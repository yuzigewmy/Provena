---
name: lit-synthesis
description: >-
  Guides PaSa-style two-stage deep literature search (Crawler -> Selector),
  three-library quorum citation discovery, and critique-matrix literature review
  synthesis without citation hallucination or claim-abstract mismatch.
---

# 两段式深搜与文献批判综述工作流（Literature Synthesis）

本 Skill 融合 `literature-v1` 批判综述流程与 `PaSa` 两阶段深搜范式，配合出沙箱三库 2/3 法定人数交叉验真与摘要-主张对齐门禁。

## 执行步骤
1. **两阶段深搜（Crawler → Selector，当开放联网检索时）**：
   - **阶段 A（广度扩展 Crawler）**：围绕研究契约的核心问题、方法流派与反例关键词开展多组检索，并顺着高相关论文的施引/被引链追踪最新进展；
   - **阶段 B（契约相关性精筛 Selector）**：逐篇核读候选文献的真实标题、年份与摘要，剔除仅表面词重合的边缘文献；将筛选通过的新增文献按如下结构写入 `out/discovered-citations.json`（严禁凭记忆猜测 DOI）：
     ```json
     [
       {
         "doi": "10.1103/PhysRevLett.92.114102",
         "title": "Exact paper title",
         "claimContext": "正文中拟引用该文献支撑的具体论断原句"
       }
     ]
     ```
   - 出沙箱门禁将自动并发查询 **Crossref + OpenAlex + Semantic Scholar（含 arXiv）** 执行 2/3 交叉验真与**摘要-主张语义对齐**；未满 2 库命中或「真 DOI 错配假结论」将被直接打回。
2. **结构化批判卡片**：基于 `.provena/verified-sources.json` 与已核验文献，按「核心问题 / 方法设定 / 数据规模与边界 / 核心结论 / 方法局限」建立对比矩阵。
3. **按问题与方法流派聚类（检查点）**：
   - 按**核心科学争议或方法演进范式**（严禁按年份罗列“某年谁做了什么”）划分二级标题；
   - 明确提炼既有流派的方法盲区与本研究切入的精确缺口。
4. **成稿与确定性核验**：
   - 每个事实或流派判断必须绑定真实对应的引用键，且正文主张严格落在被引用文献真实摘要范围内；
   - 运行 `.agents/skills/manuscript-audit/scripts/check_manuscript.py` 确保无未登记引用键、无跳级标题与虚高表述。
