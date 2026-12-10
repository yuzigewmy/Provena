---
name: academic-paper
description: >-
  Orchestrates end-to-end English academic writing across journal papers,
  humanities papers, theses, proposals, course reports, and existing-materials
  synthesis, enforcing the 12 anti-defensive narrative rules and evidence-locked
  de-AI humanization.
---

# Academic Paper & Scholarly Writing Workflow

This skill orchestrates `paper-v1`, `humanities-paper-v1`, `thesis-v1`, `proposal-v2`, `course-paper-v1`, `course-report-v1`, and `existing-materials-v1` for English manuscripts.

## Step 1: Progressive Genre Disclosure
Read ONLY the target genre section in [genre-specs.md](./references/genre-specs.md) so unrelated genre templates do not dilute context.

## Step 2: 12 Anti-Defensive Academic Narrative Rules
Treat a manuscript as a **scientific bulletin of verified findings**, never an apologetic lab diary:
1. **Strike Directly in Paragraph 1**: Open the Introduction with the concrete domain bottleneck and your sharpest quantitative/theoretical advance—ban throat-clearing clichés (*"In recent years, with the rapid proliferation of..."*).
2. **Lead with Findings Before Caveats**: Present the primary result and evidence before qualifying secondary edge conditions.
3. **Single Argumentative Duty per Experiment**: Assign every table, figure, and ablation a single falsifiable sub-question in the outline before drafting; cut redundant displays.
4. **Frame Trade-offs as Intentional Design Choices**: Express approximations and complexity trade-offs with quantified cost-benefit bounds rather than defensive excuses.
5. **Isolate Scope Boundaries Cleanly**: Confine assumptions and scope boundaries objectively to the `Limitations` section; never self-sabotage in the `Abstract` or `Conclusion`.
6. **Falsifiable Topic Sentences**: Begin every paragraph with a claim-bearing, mechanism-specific topic sentence rather than meta-narration (*"In this subsection, Table 2 is presented"*).
7. **Direct Baseline Attribution**: Contrast prior work by structural mechanism and regime of validity, without dismissive adjectives or hedging fog.
8. **Turn Negative Ablations into Boundary Diagnostics**: Report null or degraded ablations explicitly as informative regime boundaries.
9. **Causal Progression Over Connector Stacking**: Drive transitions through logical tension and resolution; ban consecutive paragraph openings with *Moreover / Furthermore / Additionally / Notably*.
10. **Interpret Patterns, Do Not Read Tables Aloud**: Explain scaling slopes, phase transitions, anomalies, and physical mechanisms rather than reciting every cell prose-by-prose.
11. **Quantified Precision Over Hype Adjectives**: Replace *groundbreaking / revolutionary / highly novel* with exact effect sizes, confidence intervals, or asymptotic bounds.
12. **Transferable Insights in Conclusion**: Synthesize portable methodological insights and open theoretical questions rather than pasting the Abstract verbatim.

## Step 3: Evidence-Locked De-AI Calibration & Reference-Style Alignment
1. **Freeze Four Hard Anchors Verbatim Before Polishing**:
   - All empirical numbers, confidence intervals, $p$-values / $z$-scores, and complexity bounds;
   - All locked mathematical symbols and canonical terms in `.provena/MANUSCRIPT_BLACKBOARD.json`;
   - Claim scope boundaries in `research/claim-ledger.md`;
   - Every verified citation key `[@ref-…]` (zero renaming, zero unverified additions).
2. **Strip AI Stylistic Tells & Inflated Epistemic Verbs**:
   - Remove mechanical rule-of-three filler triplets, boilerplate summary sentences at the end of every subsection, and grandiose openings;
   - **Epistemic Verb Calibration**: Without a formal `Theorem / Lemma / Proof`, **never use `prove / proves / proved`** for empirical or simulation findings; calibrate strictly to `demonstrate`, `show empirically`, `indicate`, or `suggest`.
3. **Reference-Style Calibration (Optional)**:
   - When `materials/reference-style/` contains 1–2 exemplar papers from the target venue, align paragraph-length variance, active-voice cadence, and figure-callout rhythm (never copy exemplar claims or citations).

## Verification Gate
Run `.agents/skills/manuscript-audit/scripts/check_manuscript.py` (with `--blackboard` and `--ledger`) before finalizing `out/deliverable.md`—zero `error` diagnostics, zero blackboard symbol drift, and zero unproved `prove` claims.
