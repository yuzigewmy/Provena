---
name: academic-paper
description: >-
  Orchestrates end-to-end academic writing across English/Chinese journal papers,
  humanities papers, theses, proposals, course papers/reports, and existing
  materials synthesis. Use when drafting, structuring, or assembling formal
  academic deliverables.
---

# 学术论文与学位写作编排工作流（Academic Paper）

本 Skill 统一封装 Provena 的 `paper-v1`、`chinese-paper-v1`、`humanities-paper-v1`、`thesis-v1`、`proposal-v2`、`course-paper-v1`、`course-report-v1` 与 `existing-materials-v1`。

## 第一步：按体裁按需加载细则（Progressive Disclosure）
根据用户目标文体，仅读取 [genre-specs.md](./references/genre-specs.md) 中对应的体裁条目，不把无关体裁加载到上下文中。

## 通用执行步骤
1. **前置资料与边界固定**：确认研究范围、目标语言（中/英）、目标期刊或学位规格，以及已核验的文献/实验数据版本。
   - 若为「已有材料成稿」或「课程报告」，必须先产出**材料事实核对单与缺口清单**，严禁跳过事实清点直接成文。
2. **倒推叙事与大纲确认（检查点）**：
   - 先确立研究问题、核心主张（可接入 `claim-ledger`）与目标图表清单（可接入 `working-backwards`）；
   - 输出带章节任务、所需证据与篇幅预算的大纲；
   - **在此暂停，等待研究者确认大纲后再进入正文撰写。**
3. **分节写作与汇编**：调用 `section-drafting` 规范逐节起草，统一标题层级与 `[@ref-…]` 引用键，缺失数据一律标 `待补`/`TODO`。
4. **交付核验**：调用 `manuscript-audit` 执行确定性脚本检查与多视角盲审；若为开题报告，补充生成答辩高频问题与回应提纲。

## 验收标准
- 满足 [genre-specs.md](./references/genre-specs.md) 中对应体裁的必备章节与交付要点；
- 通过 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py) 终稿无 `error` 级阻塞。
