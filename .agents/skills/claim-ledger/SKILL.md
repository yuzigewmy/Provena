---
name: claim-ledger
description: >-
  Maintains a structured Claim-Evidence Ledger (research/claim-ledger.md) that
  binds every scholarly claim to verified citations, experiment versions,
  uncertainty bounds, counterexamples, and target figures. Use before drafting
  or when updating manuscript claims after new data arrives.
---

# 主张-证据账本工作流（Claim-Evidence Ledger）

本 Skill 将科研写作从“自由文本扩写”升级为“从已核验账本编译”，防止长文写作时出现证据漂移或结论超范围。

## 执行步骤
1. **初始化或读取账本**：读取项目中的 `research/claim-ledger.md`；若不存在，基于 [claim-ledger.md](../../../web/src/research-templates/claim-ledger.md) 创建。
2. **结构化登记每条核心主张**：
   - 每行固定包含：`Claim ID`（如 `C1`、`C2`）、`核心主张`、`支撑证据（文献键/实验任务/数据版本与行号）`、`数值与不确定性`、`成立边界与反例`、`对应图表/章节`、`状态（待证 / 已证 / 部分成立 / 已推翻）`。
3. **证据交叉核验**：
   - 凡标记为 `已证` 的主张，其「支撑证据」栏不得为空、不得含 `待补`/`TODO`；
   - 当上游 CSV、PDF 或实验结果换版时，将关联 Claim 状态重置为 `待复核` 并记录受影响章节。
4. **按账本编译正文**：
   - 起草某章节时，只允许围绕挂接到该章节的 Claim ID 展开论证；
   - 状态为 `待证` 或 `部分成立` 的主张，正文中必须降级措辞或显式标注 `待补`，严禁写成既定事实。
5. **脚本校验**：运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py)（传入 `--ledger research/claim-ledger.md`）统计各状态主张数量并检测无证据的 `已证` 项。

## 验收标准
- 所有进入结论章节的主张均在账本中有对应 `Claim ID` 且状态为 `已证`；
- 无任何 `已证` 主张缺少具体数据版本或引用出处。
