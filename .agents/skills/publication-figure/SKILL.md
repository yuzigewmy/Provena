---
name: publication-figure
description: >-
  Implements the 5-step reference-driven academic illustration pipeline
  (Retriever -> Planner -> Stylist -> Visualizer -> VLM Critic) inspired by
  PaperBanana / PaperVizAgent. Enforces paired editable vector/code sources
  (SVG/TikZ/Matplotlib) alongside high-resolution rendered figures.
---

# 参考驱动的五步科研制图闭环（Publication Figure）

本 Skill 吸收 `dwzhu-pku/PaperBanana`（`PaperVizAgent`）的五步学术插图架构，专门面向顶刊论文架构图、复杂网络拓扑/相变图、实验消融对比图与数学建模流程图。**严禁拿纯扩散生图模型直接绘制含文字或定量数值的科研图表**；坚持「代码/矢量出图 + VLM 视觉审图纠偏 + 源码与渲染图成对落库」。

## 五步标准流水线

### ① Retriever（学科构图范式匹配）
- 根据图类型匹配对应学术视觉范式：
  - **系统/方法架构图**：左→右或上→下清晰层级（不超过 3 层、单框文字 ≤ 14 个汉字或 28 个英文字符），用虚线/实线严格区分数据流与控制反馈流；
  - **定量统计/动力学相变图**：双栏半宽（`3.35 in`）或通栏全宽（`6.9 in`），必须带误差棒/置信区间阴影、零模型基线虚线与清晰图例；
  - **复杂网络拓扑/社团图**：固定随机布局种子、标注节点尺寸与颜色物理映射，并给出边表 SHA-256 口径。
- 若 `materials/reference-style/` 提供目标期刊范图，参考其版面留白比例与子图编号风格（`(a)`, `(b)`, `(c)`）。

### ② Planner（信息密度压缩与视觉动线）
- 动笔前先列出结构化图规划：
  1. 本图唯一核心 takeaway（1 句话，直接呼应 `research/claim-ledger.md` 中对应 Claim ID）；
  2. 元素清单与视觉阅读顺序（Z 字形或自左向右）；
  3. 数据源绑定（指向 `materials/` 或 `out/artifacts/*.csv` 的真实数据文件与精确列名，严禁手填估算点）。

### ③ Stylist（色盲友好与出版级字号规范）
- **色板硬规范**：默认采用 Okabe-Ito 色盲安全色板（`#0072B2`, `#E69F00`, `#009E73`, `#D55E00`, `#CC79A7`, `#56B4E9`, `#4D4D4D`），同一子图主色不超过 5 种；
- **字号硬规范**：按实际打印尺寸计算，坐标轴标签与正文最小可读字号等效 ≥ `8 pt`，禁用 4 pt 蚂蚁字；
- **去图表垃圾（Chartjunk）**：去掉多余 3D 阴影、顶部与右侧多余边框（`top/right spines off`），网格线保持极淡低对比度。

### ④ Visualizer（可编辑源码 + 高清渲染成对交付）
- 所有图表必须输出到 `out/artifacts/`，且**强制成对保存可编辑源码与高清渲染图**：
  - 架构图 / 流程图：`figN_<slug>.svg`（标准 UTF-8 矢量源码，避免 `foreignObject` 跨端乱码）+ `figN_<slug>.png`（300 DPI 渲染图）；或 LaTeX 项目输出 `figN_<slug>.tex`（TikZ）；
  - 定量数据图：`figN_<slug>.py`（自包含可复现 Matplotlib/Python 绘图脚本，固定 `seed`）+ `figN_<slug>.svg` + `figN_<slug>.png`（300 DPI）。

### ⑤ VLM Critic（视觉审图官自动复核与迭代重绘）
- 渲染出 PNG 后，经 Provena `direct-http` 视觉旁路（或 `image_review`）执行视觉检查：
  1. 检查所有文字标签是否与线条、框体或图例重叠/裁切；
  2. 检查坐标轴单位、数值范围与正文 `MANUSCRIPT_BLACKBOARD.json` 指标完全一致；
  3. 检查图注（Caption）是否自包含且在正文中已被显式引用（消除孤儿图）。
- 若 VLM Critic 返回 `pass: false`，根据 `redrawInstructions` 原地修改源码重新渲染（最多迭代 2 轮），直至视觉复核通过。

## 验收标准
- `out/artifacts/` 中每张图均包含「可编辑源码（`.py` / `.svg` / `.tex`）+ 高清渲染图（`.png` / `.svg`）」；
- 零文字重叠、零轴标签截断、零编造数据点，且与正文图号和黑板数值 100% 对齐。
