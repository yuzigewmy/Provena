---
name: contest-and-ip
description: >-
  Guides competition modeling (22 math modeling contests and big data contests)
  and intellectual property documentation (patent technical disclosures with
  diagrams and software copyright manuals/samples). Use for math modeling,
  data science competitions, patent disclosures, or software registration packs.
---

# 竞赛建模与知识产权交付工作流（Contest & IP）

本 Skill 沉淀 Provena 的 `math-modeling-v1`、`big-data-contest-v1`、`patent-disclosure-v2` 与 `software-registration-v2`。

## 场景 A：数学建模竞赛（22 项公开赛事规格）
1. 先读取 [math-modeling-contests.md](./references/math-modeling-contests.md) 锁定目标赛事的语言、页数上限、匿名要求与特殊附件（如美赛 `AI Use Report`）。
2. 按四步硬依赖推进：
   - **题意与数据剖析** → **问题拆解与假设（检查点）** → **模型构建、求解与灵敏度验证** → **竞赛论文与摘要核对**。
3. 核对要点：1 页独立摘要必须定量给出每问核心指标、符号说明完整、模型检验与灵敏度分析齐全、严格匿名。

## 场景 B：大数据与算法竞赛
1. 按四步硬依赖推进：
   - **赛题与数据探索（EDA）** → **特征工程与基线方案（检查点）** → **模型迭代与消融验证** → **竞赛报告与代码核对**。
2. 严守防数据泄露规则（先切分验证集再做编码/标准化），每次迭代记录本地 CV 与消融增益。

## 场景 C：专利技术交底书
1. 按五步硬依赖推进：
   - **固定技术材料** → **梳理技术方案草案（检查点）** → **编写八节技术交底稿** → **编制系统框图与操作流程图** → **核对交底成果**。
2. 核对要点：背景技术痛点、发明内容（核心构思 + 有益效果）、具体实施例细节与附图编号完全对应。

## 场景 D：软件著作权登记材料
1. 按四步硬依赖推进：
   - **固定材料与源码版本** → **编制操作手册草稿（检查点）** → **整理程序鉴别材料（每页最多 50 排版行）** → **生成申请信息核对单**。
2. 若无可用源码，基于固定软件说明与操作手册生成的示例必须显式标记为“待核对示例”。
