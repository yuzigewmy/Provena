---
name: manuscript-audit
description: >-
  Runs dual-track manuscript verification combining deterministic Python checks
  (structure, citations, claim ledger, manuscript blackboard symbol/term/metric
  drift, and unproved epistemic verbs) with four-perspective isolated blind
  reviews and closed-loop finding rechecks.
---

# 双轨稿件核验与多视角盲审工作流（Manuscript Audit）

本 Skill 融合确定性封印校验脚本与多视角异构盲审，杜绝跨章节符号漂移、幻觉引文、虚高无证动词与刷分式空话。

## 阶段一：确定性封印脚本核验（零模型幻觉）
优先执行本 Skill 内置的零依赖 Python 校验脚本（出沙箱时宿主还将使用原版干净脚本二次独立重验）：
```bash
python .agents/skills/manuscript-audit/scripts/check_manuscript.py <manuscript.md> --stage final [--blackboard .provena/MANUSCRIPT_BLACKBOARD.json] [--ledger research/claim-ledger.md] [--bib references.bib]
```
核查范围：
- **章节与层级**：必备章节识别（摘要 / 引言 / 方法或证据 / 结论 / 局限 / AI 使用披露）、标题层级跳跃（`heading_level_jump`）与 `待补` / `TODO` 残留（`placeholder`）；
- **图表闭环**：图表题注重复（`duplicate_caption`）、跳号（`caption_sequence_gap`）与正文未引用孤儿图表（`caption_unreferenced`）；
- **引用键白名单**：核查 `[@key]`、`[cite:key]`、`\cite{key}` 是否全部在已核验清单登记（`citation_missing`）；
- **全稿共享黑板一致性**：核查跨章节数学元组/符号混用（`blackboard_symbol_drift`，如前文锁 $G=(V,E)$ 后文写成 $G=(\mathcal{N},\mathcal{L})$）、锁定术语漂移（`blackboard_term_drift`）及核心实测数值漂移（`blackboard_metric_drift`）；
- **证据等级动词与绝对化断言**：拦截无定理证明却对实证/实验使用 `prove / 证明了` 的虚高无证动词（`unproved_epistemic_verb`）及绝对化过强表述（`overclaim_warning`）；
- **主张-证据账本**：拦截标记为 `已证 / verified` 却缺失支撑证据的条目（`claim_ledger_unverified`）。

## 阶段二：四视角隔离异构盲审（防同源盲区与防刷分）
1. **方法与统计视角**：对照公平性、零模型基线、样本偏差、数据泄露与正文-表格数值一致性。
2. **文献与贡献视角**：流派覆盖完整度、基线时效性、主张是否越出真实文献摘要与实验边界。
3. **逻辑与反防御叙事视角**：“问题→机制→证据→结论”闭环、首段直击度、AI 套话残留。
4. **红队证伪视角**：刻意寻找 3 个最可能导致拒稿的替代解释或反例，给出最小可复现补救实验。

## 阶段三：强类型修订工单（RevisionTicket）与逐条闭环复查
- 审稿意见按 `prose_only`（仅改文字，锁死主表数值）、`rerun_experiment`（须跑真实脚本补实验证据，严禁口头编数字）、`update_contract_ledger`（收缩主张边界并同步账本）分流处理；
- 修订后按行号与原文摘录逐条复验，仅输出 `RESOLVED`、`OPEN` 或 `UNVERIFIABLE`。
