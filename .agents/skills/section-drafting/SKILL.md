---
name: section-drafting
description: >-
  Guides controlled section-by-section academic manuscript drafting from an
  approved outline, claim ledger, and shared manuscript blackboard, enforcing
  anti-defensive paragraph structure, symbol consistency, and evidence-locked
  de-AI calibration.
---

# 分节受控起草与全稿黑板协同工作流（Section Drafting）

本 Skill 规范长论文、学位论文、开题报告与竞赛论文的分节写作与汇编，防止一次性万字生成带来的符号漂移、证据脱落与防御性废话。

## 前置检查（硬依赖）
1. 已有确认大纲或章表计划（`paper/chapter-table-plan.md`），且每节、每张图表已指派唯一论证职责。
2. 若存在 `.provena/MANUSCRIPT_BLACKBOARD.json`，起草前必须先加载其中的 `notation_table`（全局数学符号）、`locked_terms`（标准译名/缩写锁）与 `canonical_metrics`（权威实测指标）。
3. 若存在 `research/claim-ledger.md`，核对本节绑定的已验证 Claim ID。

## 执行步骤
1. **锁定大纲、符号与篇幅预算（检查点）**：
   - 正文一级分节统一用 `##`，分节内小标题严格从 `###` 递增，严禁跳级；
   - 确认每节字数预算、核心命题与绑定图表。
2. **反防御逐节起草**：
   - **可证伪主题句领衔**：每段首句直述机制判断或实证结论，禁用空洞铺垫与“本节介绍图 X”式目录句；
   - **严格遵守全稿黑板**：严禁擅自更改已锁定符号（如前节已锁 $G=(V,E)$，后节绝不可改写为 $G=(\mathcal{N},\mathcal{L})$）；本节确需新增全局符号或核心指标时，同步写入 `out/blackboard-patch.json`；
   - **引用与缺口纪律**：仅使用已核验 `[@ref-…]` 引用键；联网新发现的高相关文献写入 `out/discovered-citations.json`；缺失数据标 `待补` 并写明待补证据。
3. **锁证据「去 AI 味」校准**：
   - 冻结所有定量数值、公式符号、锁定术语与引用键一字不动；
   - 删除机械连接词堆砌（连续段首“此外 / 进一步地”）与强迫症三排比；
   - **动词证据等级对齐**：无正式定理/证明（Theorem / Proof）时，严禁对实验或仿真结果使用「证明了」，统一校准为「实验表明 / 实证显示 / 提示」。
4. **跨节汇编与封印脚本自检**：
   - 拼接终稿并以 `# 题名` 置首，核对图表编号连续且在正文全部被引用；
   - 运行 `.agents/skills/manuscript-audit/scripts/check_manuscript.py <稿件路径> --stage final` 自检至 `0` 错误后再结束交付。
