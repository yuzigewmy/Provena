---
name: publication-figure
description: >-
  Executes the five-step reference-driven scientific figure workflow
  (Retriever -> Planner -> Stylist -> Visualizer -> VLM Critic) in English to
  deliver paired editable vector/script source code and publication-grade
  rendered figures.
---

# Five-Step Reference-Driven Publication Figure Workflow

This skill implements the `PaperBanana` / `PaperVizAgent` five-step scientific visualization loop. **Every figure deliverable MUST save paired editable source code and high-resolution rendered output inside `out/artifacts/`.**

## Five-Step Closed Loop

### 1. Retriever (Domain Archetype Selection)
- **Architecture / Pipeline Schematics**: Left-to-right or top-to-bottom directed flow (`<= 5` primary modules) with explicit input/output mathematical shapes;
- **Phase Transitions & Dynamics**: Shaded uncertainty bands (`mean ± s.d.` or `95% CI`), critical-threshold dashed reference lines (e.g., $K_c$), and zoom-in insets around critical regimes;
- **Multi-Baseline & Ablation Plots**: Prefer confidence-interval line plots, raincloud/box-jitter plots, or Pareto trade-off fronts over low-density bar charts;
- **Heavy-Tailed Distributions**: Use logarithmic binning or CCDF $P(X \ge x)$ with MLE fit curves and explicit $x_{\min}$ markers.

### 2. Planner (Visual Density & Blackboard Alignment)
- Dedicate each figure to **one primary falsifiable takeaway** assigned in the outline;
- Match every axis symbol and legend label strictly to `.provena/MANUSCRIPT_BLACKBOARD.json`;
- Write a self-contained caption specifying sample sizes ($N, E$), error-bar definitions (e.g., `mean ± s.d. across 50 seeds`), and how to read key markers.

### 3. Stylist (Okabe–Ito Colorblind-Safe Palette & Typography)
- **Default to the Okabe–Ito colorblind-safe palette**:
  `#0072B2` (blue, primary method), `#D55E00` (vermilion, key baseline/threshold), `#009E73` (bluish green), `#E69F00` (orange), `#CC79A7` (reddish purple), `#56B4E9` (sky blue), `#4D4D4D` (neutral gray, null model);
- Double-encode series with distinct line styles and markers for grayscale legibility;
- Despine top/right axes, include units on every axis label, and maintain legible font hierarchy (`10–11pt` axis titles, `8.5–9.5pt` ticks/legends).

### 4. Visualizer (Paired Editable Source + High-Res Render)
- Always emit **paired artifacts** under `out/artifacts/`:
  - Data/simulation plots: reproducible `out/artifacts/<fig_name>.py` (relative paths only) + vector `out/artifacts/<fig_name>.svg` + raster `out/artifacts/<fig_name>.png` (`dpi >= 300`, `bbox_inches="tight"`);
  - Conceptual schematics: editable `out/artifacts/<fig_name>.svg` or `out/artifacts/<fig_name>.tex` + rendered `out/artifacts/<fig_name>.png`.

### 5. VLM Critic (Visual Defect Audit & Redraw)
- Audit the rendered `.png` (via host `direct-http` VLM Critic loop and bounding-box checks) against 5 failure modes:
  1. Overlapping text, colliding tick labels, or legends occluding data curves;
  2. Clipped axis titles, colorbars, or panel labels `(a), (b)`;
  3. Low contrast or over-crowded tick marks;
  4. Symbol drift relative to `.provena/MANUSCRIPT_BLACKBOARD.json`;
  5. Mismatch between figure elements and prose caption.
- Fix any detected defect in the editable `.py / .svg / .tex` source and re-render before completing the step.
