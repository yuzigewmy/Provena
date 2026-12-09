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

## 第一步：单语种按需加载细则（Progressive Disclosure）
- 根据项目语种（`zh-CN` 或 `en`）与目标文体，仅加载 [genre-specs.md](./references/genre-specs.md) 中对应单语种体裁条目，严禁中英两套长规则同场竞争稀释指令注意力。
- 若沙箱挂载了 `.provena/MANUSCRIPT_BLACKBOARD.json`，写作全程必须严格遵循其中的数学符号表、作者锁定术语与权威实验数值真值。

## 第二步：反防御性学术叙事十二准则（借鉴 anti-defensive-writing-Skill）
论文是**成果公报（Press Release），而非委屈的工作日志**：
1. **首段直击问题紧迫性与核心突破**，不在引言开头堆砌空泛背景废话。
2. **先亮最强优势与关键量化结果**，不要把最硬核的贡献埋到第 5 节。
3. **每组实验/消融必须在大纲中指派唯一论证职责**（主效应验证 / 机制拆解 / 边界鲁棒性 / 成本权衡），杜绝“跑了一堆数但不知道在证明什么”。
4. **先立论点再举证据，段落主题句必须承载可检验判断**，而非“我们做了 X，然后做了 Y”的流水账。
5. **用精确机制解释反常结果**，不要在正文中用“可能是因为……”的防御性猜测敷衍审稿人。
6. **局限性单独成段、客观划定适用边界（Scope Boundary）**，严禁在引言或结论末尾自我拆台、替审稿人写拒稿理由。
7. **方法节先给全局直觉与设计动机，再展开公式与伪代码**，保证跨子领域审稿人读懂核心思想。
8. **对比基线保持公平口径**，明确说明相同硬件、切分与超参搜索预算，不靠贬低前人衬托自己。
9. **结论节回应研究问题与贡献边界**，而非把摘要换词复读一遍。
10. **图表标题自包含（Self-Contained）**：读者只看图和图注就能理解实验设定与核心 takeaway。
11. **术语和符号全稿唯一**，首次出现定义并同步写入 `out/blackboard-patch.json`。
12. **诚实标注缺口**：尚未完成的对照或数据直写 `待补`/`TODO` 与所需证据，绝不靠模糊措辞蒙混过关。

## 第三步：锁证据「去 AI 味」与标杆论文跟写（借鉴 academic-humanizer / PaperSpine）
在分节定稿与终稿精炼阶段执行**证据锁定声调校准**：
- **硬锁定区（一字不许改）**：全部实验定量数值、误差棒/置信区间、$p$-value/$z$-score、公式符号、黑板锁定术语与 `[@ref-…]` 引用键。
- **六层 AI 腔剥离**：
  1. 删除空洞宏大起手式（如“在当今快速发展的时代”“It is worth noting that”“delve into”“tapestry”）；
  2. 清除机械连接词堆砌（连续段落滥用“此外/与此同时/值得注意的是/Moreover/Furthermore”）；
  3. 打破强迫症三段排比与对称空话，改用长短句交错的具体科学陈述；
  4. **动词强度严格匹配证据等级**：无完整数学定理证明时严禁使用 `prove` / `彻底证明`，按证据强弱选用 `demonstrate`、`show empirically`、`indicate` 或 `suggest`；
  5. 删减无信息量的自我吹嘘形容词（`groundbreaking`、`unprecedented`、`革命性`），改用具体基线提升幅度与显著性说话；
  6. **标杆跟写校准**：若 `materials/reference-style/` 下存在 1–2 篇目标顶刊或作者本人代表作，提取其段落密度、公式过渡句法与图表引用节奏进行风格对齐（仅学行文节奏，绝不抄袭原句）。

## 通用执行步骤
1. **前置资料与边界固定**：确认研究范围、目标语言、目标期刊规格及已核验的文献/实验数据版本；已有材料成稿须先产出事实核对单与缺口清单。
2. **倒推叙事与大纲确认（检查点）**：确立研究问题、核心主张（接入 `claim-ledger`）、实验论证角色与目标图表清单（接入 `working-backwards`）；输出带篇幅预算的大纲，**等待研究者拍板后再起草正文**。
3. **分节写作与汇编**：遵循 `section-drafting` 逐节起草，统一黑板符号、标题层级与 `[@ref-…]` 引用键，缺失数据一律标 `待补`/`TODO`。
4. **交付核验**：交卷前自调 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py)（携带 `--blackboard` 与 `--ledger`）确认无 `error` 级阻塞，随后进入异构盲审。
