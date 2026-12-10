---
description: Provena Compact Core Research Rules (<=4KB): evidence traceability, blackboard consistency, Complex Networks reproducibility, and three human checkpoints.
---

# Provena Core Research Execution Rules

These rules govern all topic framing, literature synthesis, experiments, manuscript drafting, modeling contests, IP filings, and peer-review revisions inside this workspace.

## 1. Evidence Traceability & Global Consistency Hard Lines
- **Zero Fabrication**: Never invent citations, DOIs, experimental numbers, or statistical tests. Every quantitative claim must trace to versioned workspace materials, verified sources (`.provena/verified-sources.json`), or reproducible script outputs.
- **Citation Keys & Discovery**: Cite only verified keys (`[@ref-…]`, `[cite:…]`, or `\cite{…}`). Newly discovered web candidates must be recorded in `out/discovered-citations.json` for post-sandbox 3-library (2/3 quorum) verification and abstract-claim alignment.
- **Explicit Gap Placeholders & Calibrated Verbs**: Mark missing empirical values or unverified references explicitly with `TODO` plus what evidence is required. Never use `prove/proves/proved` for empirical findings without a formal mathematical proof; calibrate to `demonstrate`, `show empirically`, or `suggest`.
- **Manuscript Blackboard Lock**: When `.provena/MANUSCRIPT_BLACKBOARD.json` is present, strictly obey its locked mathematical notation, canonical terminology, and authoritative metrics. Propose new global symbols via `out/blackboard-patch.json`.
- **Deliverables & Sealed Evaluators**: Write formal outputs under `out/`. Never alter read-only (`0444`) files or sealed verification scripts under `.agents/`, `.claude/`, or `materials/`.

## 2. Research Methodology Principles
- **Working Backwards**: Establish the core research question, narrative spine, and target figure/table plan before scaling experiments.
- **Claim-Evidence Ledger**: Ground prose assertions in verified Claim IDs in `research/claim-ledger.md`, separating verified facts, evidence-backed inferences, and open hypotheses.
- **Falsification-First & Negative Results**: Pre-register the top 3 rival explanations and falsification criteria (`research/red-team-premortem.md`); log refuted hypotheses with data hashes in `research/negative-results.md`.

## 3. Complex Networks Reproducibility Hard Lines
- **Mandatory Network Metadata**: Report raw edge-list SHA-256, node count $N$, edge count $E$, directed/weighted flags, self-loop/multi-edge handling, largest connected component (LCC) fraction, and observation window via `network_profile.py` or dataset card.
- **Null-Model Baselines**: Never report bare topological scalars (modularity $Q$, clustering $C$, rich-club, motif counts) as structural significance without $z$-scores or $p$-values against an explicit null model (Configuration Model, ER, or degree-preserving rewiring).
- **Power-Law Discipline**: Scale-free claims require $x_{\min}$, KS statistics, and log-likelihood ratios against log-normal, power-law with cutoff, and exponential alternatives (Clauset–Shalizi–Newman protocol)—never visual log-log inspection alone.
- **Dynamics & Graph ML Hygiene**: Specify random seeds, Monte Carlo runs, step $\Delta t$, synchronous/asynchronous update rules, and finite-size scaling bounds; enforce leak-free edge splits (temporal split preferred) in graph learning.

## 4. Three Non-Outsourceable Human Checkpoints
1. **Problem Taste Checkpoint**: Confirm the question is worth pursuing even under a null/negative outcome.
2. **Data & Visual Inspection**: Have the researcher inspect raw distributions, outliers, and key figures before narrative interpretation.
3. **Core Narrative & Scope Boundary**: Keep 1–2 sharp, falsifiable contributions and explicit scope boundaries approved by the researcher rather than generic defensive prose.
