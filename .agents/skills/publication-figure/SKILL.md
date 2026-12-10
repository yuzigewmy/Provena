---
name: publication-figure
description: >-
  Executes the five-step reference-driven scientific figure workflow
  (Retriever -> Planner -> Stylist -> Visualizer -> VLM Critic) to produce
  paired editable vector/script source code and publication-grade rendered
  figures.
---

# 五步参考驱动科研制图工作流（Publication Figure）

本 Skill 融合 `PaperBanana` 与 `PaperVizAgent` 科研视觉规范，适用于架构方法图、复杂网络拓扑/相变图、数模求解可视化与实验消融统计插图。**所有科研插图强制执行「可编辑源码 + 渲染高清图」双存交付**。

## 五步闭环流程

### ① Retriever（学科构图范式匹配）
- 根据数据形态与论证职责选定标准学术构图：
  - **机制/方法总览图**：左→右或上→下有向流水线，模块不超过 5 个主框，输入张量/图结构与输出损失闭环标清；
  - **相变与动力学曲线**：主曲线带误差带（均值 ± 标准差 / 95% CI），内嵌临界区间局部放大子图（Inset）并标明理论阈值虚线（如 $K_c$）；
  - **多基线对比与消融**：优先点线置信区间图、雨云图/箱线散点叠加图或 Pareto 前沿图，避免信息密度极低的纯柱状图；
  - **重尾/度分布图**：采用对数分箱（Log-binning）或互补累积分布（CCDF $P(X \ge x)$），叠加最大似然拟合线与 $x_{\min}$ 竖线。

### ② Planner（信息密度压缩与视觉动线）
- 单图只承载 **1 个核心论证结论**（与大纲指派职责一一对应）；
- 图中所有数学符号必须与 `.provena/MANUSCRIPT_BLACKBOARD.json` 的 `notation_table` 完全一致；
- 图注（Caption）必须自包含：交代样本规模/网络 $N,E$、零模型或误差棒定义（如 `mean ± s.d. over 50 seeds`）及核心拐点读法。

### ③ Stylist（色盲安全色板与出版级排版）
- **强制默认使用 Okabe–Ito 色盲安全调色板**：
  `#0072B2`（深蓝，主方法）、`#D55E00`（朱红，强基线/临界线）、`#009E73`（青绿）、`#E69F00`（琥珀）、`#CC79A7`（紫红）、`#56B4E9`（天蓝）、`#4D4D4D`（中性灰，零模型/背景基线）；
- 同时配合线型（实线/虚线/点划线）与点形（圆/方/三角）双重编码，保证黑白打印仍可区分；
- 去除顶部与右侧多余边框（`top/right spines off`），坐标轴必须带物理量与单位，字号层级统一（轴标题 `10–11pt`、刻度与图例 `8.5–9.5pt`）。

### ④ Visualizer（生成可编辑源码并渲染高清图）
- 在 `out/artifacts/` 下**成对输出可编辑源码与高清渲染图**（缺一不可）：
  - 统计与仿真图：保存零硬编码绝对路径的复现实验绘图脚本 `out/artifacts/<fig_name>.py`，并渲染导出矢量 `out/artifacts/<fig_name>.svg`（或 `.pdf`）及高清位图 `out/artifacts/<fig_name>.png`（`dpi >= 300`，`bbox_inches="tight"`）；
  - 方法架构与示意图：保存标准 `out/artifacts/<fig_name>.svg` 或 TikZ `out/artifacts/<fig_name>.tex`，并渲染配套 `out/artifacts/<fig_name>.png`。

### ⑤ VLM Critic（视觉审图与自动重绘修正）
- 渲染出 `.png` 后，必须针对以下 5 项高频视觉缺陷逐项核查（在宿主工作流中自动接入 `direct-http` VLM 视觉审图旁路，沙箱内亦须校验几何边界）：
  1. **标签重叠与遮挡**：图例遮挡数据曲线、节点标签或公式互相叠字；
  2. **边缘裁切**：长坐标轴标题、色标（Colorbar）或子图编号 `(a)(b)` 被画布边缘截断；
  3. **低对比度与过密刻度**：浅黄/浅灰文字看不清、坐标轴刻度数字挤成一团；
  4. **黑板符号不一致**：图中轴标签符号与正文/黑板不一致；
  5. **图注脱节**：图注声称的子图或虚线在图中不存在。
- 一旦检出任一视觉缺陷，直接修改 `.py / .svg / .tex` 源码重新渲染，直至零重叠、零裁切、符号 100% 对齐。
