---
name: lit-synthesis
description: >-
  Guides two-stage PaSa deep literature discovery, multi-source verified citation
  synthesis, theme clustering, critique matrix, and manuscript drafting.
---

# 文献深搜与批判综述工作流（Literature Synthesis）

本 Skill 沉淀 Provena 的 `literature-v1` 流程，并吸收 `bytedance/pasa` 两阶段检索与 `OpenDraft` / `PaperQA` 强验真溯源范式，彻底避免「流水账堆砌」与「假 DOI / 张冠李戴」。

## 前置检查（硬依赖）
1. 优先固定 `.provena/verified-sources.json` 中本轮已核验的文献列表（DOI、元数据、真实摘要节选）。
2. 当允许 CLI 联网搜索补充最新文献时，必须严格遵守下方 **PaSa 两阶段深搜纪律**，并将所有新发现候选文献写入 `out/discovered-citations.json`，接受出沙箱 **Crossref + OpenAlex + Semantic Scholar 三库 2/3 交叉验真与摘要-主张对齐检查**。
3. 严禁杜撰 DOI、作者或年份；未检索到可靠真文献的流派必须显式标 `待补`/`TODO` 并附推荐检索式。

## PaSa 两阶段联网深搜纪律（借鉴 bytedance/pasa）
1. **阶段一 · Crawler（广度扩展与引文顺藤摸瓜）**：
   - 从研究契约拆出 3–5 组核心同义检索词（中/英术语 + 经典方法名），执行多轮检索并追踪高引基石论文及其 2024–2026 年最新后继工作；
   - 收集候选论文的**真实 DOI 或 arXiv ID**、题名、第一作者与年份。
2. **阶段二 · Selector（精读摘要与相关性过滤）**：
   - 逐篇核对候选论文的真实摘要/结论与当前研究契约的相关性，淘汰仅标题含关键词但问题设定无关的噪音；
   - 按如下结构输出 `out/discovered-citations.json`，并附上正文引用该论文的 `claimContext` 供门禁做摘要-主张对齐检查：
     ```json
     [
       {
         "doi": "10.1103/PhysRevE.xxx",
         "arxivId": "",
         "title": "Exact Verified Title",
         "authors": ["First Author", "Second Author"],
         "year": 2025,
         "claimContext": "该文献在多层网络 Kuramoto 同步模型中发现高阶耦合诱发爆炸同步"
       }
     ]
     ```

## 综述撰写步骤
1. **抽取批判维度**：对每篇已验真文献抽取「核心问题 / 方法设定 / 数据与边界 / 主要结论 / 方法局限」，构建结构化对比矩阵。
2. **主题聚类与争议提炼（检查点）**：按**研究问题、方法范式或核心争议**而非编年流水账划分主题，提炼共识、分歧与具体研究缺口；**暂停待研究者确认主题结构**。
3. **撰写综述稿件**：一级标题写题名，二级标题组织各主题；每条判断绑定 `[@ref-…]` 引用键并严守摘要语义一致；文末单列「局限与待补文献」。
4. **确定性核验**：交卷前运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py) 检查引用键、标题层级与残留 `待补`。

## 验收标准
- 正文不存在未验真引用键或摘要-主张错配（`citation_claim_mismatch`）；
- 每个主题小节均包含至少 1 处跨流派横向比较与方法局限评述。
