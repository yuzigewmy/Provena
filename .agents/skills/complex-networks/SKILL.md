---
name: complex-networks
description: >-
  Guides end-to-end Complex Networks and Network Science research workflows
  including dataset profiling, null-model validation, power-law testing,
  dynamical/robustness simulation protocols, graph ML anti-leakage checks,
  and domain-specific manuscript review. Use whenever working on complex
  networks, graph analysis, spreading/synchronization dynamics, community
  detection, higher-order/temporal/multilayer networks, or GNN experiments.
---

# 复杂网络研究全链路工作流（Complex Networks）

本 Skill 面向复杂网络与网络科学研究场景，统一串联数据集体检、零模型对照、动力学/鲁棒性仿真协议、主张-证据账本与顶刊审稿自查。

## 第一步：按需加载领域方法论规范
在设计实验或审阅复杂网络稿件前，先按需读取 [methodology-standards.md](./references/methodology-standards.md) 中对应主题小节（拓扑与幂律 / 零模型 / 社团与高阶网络 / 动力学与渗流 / 图学习防泄露 / 双轨期刊审稿口径）。

## 执行步骤

### 1. 网络数据集建档与边表体检（硬前置）
- 若项目已有边表文件（`.csv` / `.tsv` / `.edgelist` / `.txt`），先运行零依赖体检脚本生成带 SHA-256 指纹的基础网络元数据：
  ```bash
  python .agents/skills/complex-networks/scripts/network_profile.py <edges.csv> [--directed] [--skip-header] [--markdown]
  ```
- 将输出写入或更新至 `research/network-dataset-card.md`（参考模板 [network-dataset-card.md](../../../web/src/research-templates/network-dataset-card.md)），显式锁定：
  - $N$、$E$、有向/无向、加权/无权、去自环/去重边策略、最大连通片（LCC）占比、时间戳与快照窗口。

### 2. 红队预演与零模型/基线锁定（检查点）
- 结合 `research/red-team-premortem.md`，提前列出最容易推翻结论的 3 个网络学替代解释（如度异质性假象、采样偏差、有限尺寸效应、时间泄露）。
- 明确每条核心主张对应的**零模型对照**（如 Configuration Model、ER、度保持重连次数 $M$）与显著性口径（$z$-score / 经验 $p$-value）。
- **在此暂停，等待研究者确认数据集口径、零模型基线与核心研究问题。**

### 3. 动力学仿真 / 鲁棒性 / 图算法实验协议
- 基于 [network-simulation-protocol.md](../../../web/src/research-templates/network-simulation-protocol.md) 起草 `research/network-simulation-protocol.md`：
  - 固定随机种子列表、蒙特卡洛重复次数、步长 $\Delta t$、初始感染/攻击节点策略、参数扫掠网格；
  - 安排最小可证伪检验（小规模合成网络 ER/BA/SBM 验证边界与解析极限）→ 实证网络主实验 → 灵敏度与有限尺寸缩放检验。
- 将每条实证结论登记到 `research/claim-ledger.md`（调用 `claim-ledger` 规范）；失效基线或未观测到预期相变的结果记录到 `research/negative-results.md`。

### 4. 成稿核验与复杂网络专项自查
- 运行 [check_manuscript.py](../manuscript-audit/scripts/check_manuscript.py) 做确定性检查（章节、标题跳级、图号跳号、孤儿图表、引用键、过强断言与主张账本核对）。
- 核对稿件是否满足领域红线：数据集表口径齐全、零模型统计显著性完整、无目测幂律宣言、仿真参数可复现、图学习无边泄露。
- 发起多视角盲审时，建议优先运行 `[视角:方法与统计]` 与 `[视角:红队证伪]` 独立核查。

## 验收标准
- 所有实证网络表格均绑定输入文件 SHA-256 与清洗规则；
- 不存在无零模型对照的显著性宣称、无 $x_{\min}$ / 似然比的幂律宣称或未披露种子的仿真曲线。
