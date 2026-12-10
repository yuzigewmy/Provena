---
name: academic-paper
description: >-
  Orchestrates end-to-end academic writing across journal papers, humanities
  papers, theses, proposals, course reports, and existing-materials synthesis,
  integrating the 12 anti-defensive narrative rules and evidence-locked de-AI
  calibration.
---

# 学术论文与学位写作编排工作流（Academic Paper）

本 Skill 统一编排 `paper-v1`、`chinese-paper-v1`、`humanities-paper-v1`、`thesis-v1`、`proposal-v2`、`course-paper-v1`、`course-report-v1` 与 `existing-materials-v1`。

## 第一步：按体裁渐进加载（Progressive Disclosure）
仅读取 [genre-specs.md](./references/genre-specs.md) 中与当前文体匹配的小节，不将无关体裁塞入上下文。

## 第二步：反防御性学术叙事 12 准则（论文是成果公报，不是委屈的工作日志）
1. **首段直击突破**：引言首段直接点明领域核心瓶颈与我方最强定量/理论突破，严禁“近年来随着……飞速发展”式空洞铺垫。
2. **结论先行于免责声明**：每节与每段先亮出核心发现与证据，再交代适用前提，不在亮出成果前先自我矮化。
3. **实验唯一职责制**：动笔前在大纲中为每组实验与消融指派唯一论证职责（回答哪一个子问题），无职责的凑数图表一律剔除。
4. **取舍正面定性**：方法设计中的近似或折中按“受控工程/理论权衡（量化收益与代价）”表述，不写成抱歉式辩解。
5. **客观划定适用边界（Scope Boundary）**：局限性统一归入 `局限 / Limitations` 节客观界定样本与假设边界，严禁在摘要或结论段替审稿人写拒稿理由。
6. **可证伪主题句**：每个自然段首句必须是带主语和机制判断的可检验命题，而非“本节将介绍表 2”式目录句。
7. **基线公平直述**：对比前人工作直指机制差异与适用场景，禁用贬损性形容词或含糊其辞的防御套话。
8. **负结果转化为边界诊断**：失效消融或反例作为揭示机制失效阈值的有效诊断证据正面呈现。
9. **因果推进替代机械连接词**：段落衔接依靠“问题—张力—机制—验证”逻辑链推进，禁止连续堆砌“此外 / 进一步地 / 值得注意的是”。
10. **图表领衔解读**：正文聚焦趋势斜率、相变拐点、异常样本与机制解释，不把表格数字逐格复述成流水账。
11. **精确量化替代夸张形容词**：删除“极具创新性、颠覆性、前所未有”等无信息量修饰，用相对增益、置信区间或复杂度阶数说话。
12. **结论凝练可迁移洞见**：结论段提炼可迁移至相邻问题的方法论洞见与开放理论前沿，不重复粘贴摘要原句。

## 第三步：锁证据「去 AI 味」与标杆论文跟写校准
1. **先锁死四类硬锚点（一字不许动）**：
   - 所有实测数值、置信区间、$p$-value / $z$-score 与复杂度阶数；
   - `.provena/MANUSCRIPT_BLACKBOARD.json` 中锁定的数学符号与标准术语；
   - `research/claim-ledger.md` 中的主张边界；
   - 所有已核验引用键 `[@ref-…]`（严禁改名或增删）。
2. **剥离典型 AI 学术腔与虚高动词**：
   - 删除强迫症“三排比”空话、空洞宏大排比开头及段尾万能升华句；
   - **证据等级动词校准**：凡无严格数学定理与完整证明（Theorem / Lemma / Proof），**严禁对实证或实验结果使用「证明了 / 严格证明」**，必须按证据强度校准为「实验表明 / 实证结果显示 / 统计结果支持 / 提示」。
3. **标杆样文风格跟写（可选）**：
   - 若 `materials/reference-style/` 下挂载了 1–2 篇目标顶刊标杆论文，提取其段落长度分布、主被动语态比例与图表穿插节奏对齐行文体感（仅学结构节奏，严禁借用样文事实或引文）。

## 通用执行与验收闭环
1. **前置核点 → 倒推大纲确认（检查点） → `section-drafting` 受控起草 → `manuscript-audit` 封印脚本与盲审验收**。
2. 交付前必须运行 `.agents/skills/manuscript-audit/scripts/check_manuscript.py`（携带 `--blackboard` 与 `--ledger`），确保 `0` 错误且无跨节符号漂移与虚高无证动词。
