# Provena 复杂网络（Complex Networks）研究特化蓝图

本文档定义 **Provena** 在**复杂网络与网络科学**方向的研究方法论规范、技术架构与分阶段演进路线。

---

## 一、特化目标与核心痛点

复杂网络研究横跨统计物理（*Nature Physics / PRL / PRE / Chaos*）与计算科学（*Nature Communications / IEEE TKDE / KDD / WWW / NeurIPS*），在实际研究与投稿中最常引发返修或拒稿的 5 类问题为：

1. **数据集预处理黑箱**：未记录去自环、去重边、无向化、最大连通片（LCC）截取与时间戳切分口径，导致审稿人无法复现基础统计量（$N, E, \langle k \rangle$）。
2. **缺少零模型基线对照**：裸报模块度 $Q$、富人俱乐部、同配性或高阶模体频次，未与 Configuration Model / 度保持重连零模型给出 $z$-score 或 $p$-value 检验。
3. **重尾与标度律误判**：仅凭双对数坐标散点图目测宣称“无标度/幂律”，未按 Clauset–Shalizi–Newman 范式报告 $x_{\min}$、KS 检验及与对数正态/截断幂律的似然比对比。
4. **动力学仿真与攻击实验不可复现**：SIR/SIS/阈值级联、Kuramoto 同步与蓄意攻击未固定随机种子、蒙特卡洛次数、时间步长 $\Delta t$ 及有限尺寸效应边界。
5. **图机器学习链路泄露与基线陈旧**：链路预测/节点分类未采用严格时间切分或负采样隔离，测试边信息泄露至特征与消息传递层。

Provena 依托已有的 **SHA-256 内容寻址、项目隔离、主张-证据账本、确定性检查与多视角隔离盲审** 基座，按四个阶段完成复杂网络全链路特化。

---

## 二、分阶段演进路线

### Phase 1：方法论规范、模板与 Agent Skills 闭环（已落地）
- **专项规则红线**：[.agents/rules/AGENTS.md](../.agents/rules/AGENTS.md) 明确网络元数据披露、零模型检验、幂律纪律、动力学可复现口径与图学习防泄露红线。
- **专项 Skill 套件**：[.agents/skills/complex-networks/SKILL.md](../.agents/skills/complex-networks/SKILL.md) 与 [methodology-standards.md](../.agents/skills/complex-networks/references/methodology-standards.md) 覆盖从边表建档到顶刊投稿审稿的完整闭环。
- **零依赖边表快速体检**：[.agents/skills/complex-networks/scripts/network_profile.py](../.agents/skills/complex-networks/scripts/network_profile.py) 对 `.csv` / `.tsv` / `.edgelist` 生成带输入文件 SHA-256 指纹的基础网络统计表（$N, E$, 密度, 自环, 重边, 连通分量与 LCC 占比, $\langle k \rangle$, $k_{\max}$, $\langle k^2 \rangle / \langle k \rangle$, 全局传递性与平均局部聚类系数）。
- **专用研究模板接入工作台**：新增 [network-dataset-card.md](../web/src/research-templates/network-dataset-card.md)（`research/network-dataset-card.md`）与 [network-simulation-protocol.md](../web/src/research-templates/network-simulation-protocol.md)（`research/network-simulation-protocol.md`），与 `research/claim-ledger.md` 和「研究记忆面板」实时联动。

### Phase 2：本地高精度复杂网络拓扑与零模型计算引擎（`internal/netsci` 规划）
在保持零外部强依赖与单文件部署优势的前提下，新增纯 Go `internal/netsci` 模块（并与受限 Python 沙箱 `networkx` / `graph-tool` / `igraph` 互补）：
- **标准图格式解析**：EdgeList、CSV/TSV、GraphML、GEXF、邻接矩阵安全流式解析，自动登记原件 SHA-256 与清洗审计日志（自环/重边/孤立点统计）。
- **经典与高阶拓扑指标**：
  - 宏观结构：度分布 CCDF、幂律拟合与 Clauset–Shalizi–Newman 似然比检验、同配系数 $r$、平均聚类系数与全局传递性、最大连通片与直径/全局效率。
  - 中观与微观结构：度/介数/接近/特征向量/PageRank/k-core 中心性、社团划分（Louvain / Leiden 模块度 $Q$ 与 NMI/ARI 稳定性）、超图与单纯复形高阶度/模体统计。
- **零模型自动对照套件**：Erdős–Rényi（$G(N, E)$）、Configuration Model（度序列保持重连，可配 $M \ge 100$ 次采样），自动输出实测值 vs 零模型均值/标准差、$z$-score 与经验 $p$-value，并绑定为可挂载到稿件的证据报告。

### Phase 3：动力学仿真、网络鲁棒性与配对计算节点扩展
- **传播与级联仿真工作台**：内置 SIR / SIS / SEIR / 线性阈值（LT）/ 独立级联（IC）与 Kuramoto 振子同步模板，统一通过受限 Python 沙箱或远程计算节点（`cmd/research-compute`）批量扫参运行。
- **鲁棒性与关键节点基准**：随机故障、静态/自适应度攻击、介数攻击、Collective Influence（CI）拆解曲线自动计算 LCC 崩塌积分 $R$ 与渗流临界点 $q_c$。
- **结果回流主张账本**：每次仿真产出绑定输入边表 SHA-256、脚本版本 SHA-256 与随机种子列表，自动对接 `evidenceTaskIds` 与论文正文数值核对。

### Phase 4：复杂网络出版级图表与双轨期刊审稿特化
- **矢量科研图表模板**：一键输出符合期刊规范的双对数度分布 CCDF 图、多策略鲁棒性崩塌对比曲线、相变热图（$(\beta, \mu)$ 或耦合强度 $K$）、邻接矩阵重排块图（SVG / 矢量 PDF）。
- **审稿视角深度增强**：在多视角隔离盲审中扩展物理期刊（重标度律、解析近似与有限尺寸缩放）与计算机会议（重基线时效、消融完整度与时间切分防泄露）双轨检查项。

---

## 三、目录与工作流推荐约定

在单个复杂网络研究项目中，推荐采用以下工作区文件结构：

```text
research/
├── brief.md                       # 研究简报与核心问题
├── network-dataset-card.md        # 网络数据集元数据、清洗口径与 SHA-256 指纹
├── contract.md                    # 研究边界与交付契约
├── red-team-premortem.md          # 3 个致命替代解释与 Kill Criteria
├── network-simulation-protocol.md # 零模型、动力学仿真与鲁棒性实验协议
├── claim-ledger.md                # 主张-证据账本（逐条绑定数据/仿真版本）
├── experiment-log.md              # 实际运行日志与偏差记录
└── negative-results.md            # 失效假设与负结果排坑档案
paper/
├── narrative.md                   # 倒推式论文叙事骨架
├── chapter-table-plan.md          # 核心图表与章节证据映射
├── main.md                        # 主稿件（支持确定性检查与多视角盲审）
└── rebuttal-faq.md                # 审稿质疑与回复台账
```
