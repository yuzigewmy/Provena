---
description: Global scholarly writing, Complex Networks reproducibility, evidence traceability, and falsification-first research rules for Provena workspaces.
---

# Provena 科研写作与证据溯源核心红线（≤4KB 常驻）

以下硬约束适用于全部研究规划、文献综述、实验设计、稿件撰写、竞赛建模、专利软著与模拟审稿任务。

## 1. 证据与引用硬红线
- **严禁编造文献、数据、实验结果或统计指标**：一切定量数值、引文与事实陈述必须源自已固定版本的资料、已验真文献或可复现计算输出。
- **引用键强约束与三库验真**：正文仅使用已核验引用键（`[@ref-…]`、`[cite:…]`、`\cite{…}`）；联网新发现文献须写入 `out/discovered-citations.json` 并通过 Crossref / OpenAlex / Semantic Scholar 三库 2/3 交叉验真与摘要-主张对齐，严禁杜撰 DOI 或张冠李戴。
- **缺口显式占位**：缺失实测数据或文献，中文标 `待补`、英文标 `TODO`，并紧跟说明「需补何种证据」。
- **区分事实层级**：严格区分「已验证事实」「基于证据的推论」「待证假设」，严禁超出样本与条件边界过度拔高。

## 2. 方法论与全稿一致性纪律
- **倒推式写作（Working Backwards）**：大规模实验前先定叙事骨架与目标图表清单（`paper/narrative.md`、`paper/chapter-table-plan.md`）。
- **主张-证据账本与全稿黑板**：维护 `research/claim-ledger.md` 与 `.provena/MANUSCRIPT_BLACKBOARD.json`（锁死跨节数学符号、锁定术语与核心数值真值）。
- **证伪优先与负结果留痕**：高成本实验前先列 3 个替代解释与止损条件（`research/red-team-premortem.md`）；被证伪方案记入 `research/negative-results.md`。

## 3. 复杂网络（Complex Networks）专项红线
- **网络元数据必披露**：须经 `research/network-dataset-card.md` 或 `network_profile.py` 披露原始边表 SHA-256、$N$、$E$、有向/加权、去自环/重边策略、LCC 占比及时间窗口。
- **零模型基线对照**：不得裸报 $Q$、$C$、富人俱乐部或模体频次；必须对照 Configuration Model / ER / 度保持重连给出 $z$-score 或 $p$-value。
- **幂律检验纪律**：声称无标度/幂律分布须按 Clauset–Shalizi–Newman 范式报告 $x_{\min}$、KS 检验及与对数正态/截断幂律/指数分布的似然比检验，禁目测双对数图。
- **动力学仿真口径**：SIR/SIS/SEIR/级联、Kuramoto、博弈及渗流仿真须写明随机种子、蒙特卡洛次数、$\Delta t$、初始扰动、更新机制与有限尺寸边界。
- **图学习防泄露**：边切分优先时间切分，明确负采样口径，严禁测试集边参与特征计算或消息传递。

## 4. 三道不可外包的人类检查点（Hard Checkpoints）
1. **问题品味检查点**：研究问题是否值得投入？反面结论是否仍有学术价值？
2. **数据与图表肉眼核查**：写结果解读前由研究者核对原始分布、异常值与图表口径。
3. **核心叙事与贡献边界**：最终希望同行记住的 1–2 个锋利主张与适用局限必须由研究者拍板，不得稀释为平庸套话。
