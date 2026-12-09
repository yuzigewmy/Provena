---
name: manuscript-audit
description: >-
  Runs dual-track manuscript verification combining deterministic Python checks
  with multi-perspective isolated blind reviews (methodology/stats,
  literature/novelty, logic/narrative, red-team falsification) and closed-loop
  finding rechecks. Use before submission or after major manuscript revisions.
---

# 双轨稿件核验与多视角盲审工作流（Manuscript Audit）

本 Skill 融合 Provena 的确定性检查（[paper_check.go](../../../internal/workbench/paper_check.go)）、独立模拟评审（[manuscript_review.md](../../../internal/workbench/prompts/manuscript_review.md)）与修订闭环复查（[finding_recheck.md](../../../internal/workbench/prompts/finding_recheck.md)），并升级为防刷分（Anti-Goodhart）的多视角隔离盲审。

## 阶段一：确定性自动核验（先跑脚本，零模型幻觉）
先执行本 Skill 内置的零依赖校验脚本：
```bash
python .agents/skills/manuscript-audit/scripts/check_manuscript.py <manuscript.md> --stage final [--ledger research/claim-ledger.md] [--bib references.bib]
```
核查范围：
- 必备章节识别（摘要 / 引言 / 方法或证据 / 结论 / 局限 / AI 使用披露）
- 标题层级跳跃（`heading_level_jump`）
- `待补` / `TODO` 残留定位
- 图表题注重复编号（`duplicate_caption`）、编号跳号（`caption_sequence_gap`）与孤儿图表（`caption_unreferenced`）
- 引用键匹配与未登记检测（支持 `[@key]`、`[cite:key]`、`\cite{key}`）
- 绝对化过强断言提示（`overclaim_warning`）
- 主张-证据账本状态统计与无证据 `已证` 项拦截

## 阶段二：多视角隔离盲审（防止单视角泛泛而谈与刷分）
当需要深度同行评审时，按以下 4 个互不污染的视角分别独立审查（在 Provena 界面中可直接一键发起对应视角盲审，或在 Agent 中派发独立只读子代理）：
1. **方法与统计视角**：检查对照公平性、样本量与偏差、数据泄露、指标口径与正文数字一致性。
2. **文献与贡献视角**：检查关键流派遗漏、基线时效性、创新边界是否超出证据范围。
3. **逻辑与叙事视角**：检查“问题 → 方法 → 证据 → 结论”断层、摘要与正文结论一致性、段落冗余。
4. **红队证伪视角**：刻意寻找 3 个最可能导致拒稿的替代解释或反例，给出最小补救实验。

> **反刷分护栏（Anti-Goodhart）**：评审必须区分「证据硬伤（major）」与「表达润色（minor）」，严禁为了拉高模拟评分而把锋利、可检验的学术主张改写为四平八稳的空洞套话。

## 阶段三：人类取舍与闭环复查（检查点）
1. **汇总冲突由研究者拍板**：仅将 `major` 级问题和跨视角冲突呈现给研究者决定保留或修改。
2. **逐条闭环复查**：修订保存新版后，按 `originalFinding` + 新版带行号摘录逐条复验，仅输出 `RESOLVED`（必含定位行号与原文摘录）、`OPEN` 或 `UNVERIFIABLE`。
