---
name: section-drafting
description: >-
  Guides controlled section-by-section English academic manuscript drafting from
  an approved outline, claim ledger, and shared manuscript blackboard, enforcing
  anti-defensive paragraph structure, symbol consistency, and evidence-locked
  de-AI calibration.
---

# Controlled Sectional Drafting & Blackboard Synchronization

This skill governs incremental drafting and assembly for long journal articles, theses, proposals, and technical reports without cross-section symbol drift or context dilution.

## Prerequisites
1. An approved outline or figure/table plan (`paper/chapter-table-plan.md`) assigning each display item a single argumentative duty.
2. When `.provena/MANUSCRIPT_BLACKBOARD.json` exists, load `notation_table`, `locked_terms`, and `canonical_metrics` before writing a single equation or metric.
3. Verify bound Claim IDs in `research/claim-ledger.md` when present.

## Execution Steps
1. **Lock Hierarchy & Section Budgets**:
   - Top-level sections use `##`; subsections increment contiguously (`###`, `####`) with zero level jumps.
2. **Anti-Defensive Sectional Drafting**:
   - **Claim-Bearing Topic Sentences**: Open each paragraph with a concrete mechanism or finding rather than procedural meta-commentary;
   - **Strict Blackboard Obedience**: Never alias locked notation across sections (e.g., if `G=(V,E)` is locked, never write `G=(\mathcal{N},\mathcal{L})` in a later section). Propose newly introduced global notation in `out/blackboard-patch.json`;
   - **Citations & Placeholders**: Cite only verified `[@ref-…]` keys; record newly discovered candidate references in `out/discovered-citations.json`; mark missing empirical items with `TODO` + required evidence.
3. **Evidence-Locked De-AI Pass**:
   - Freeze all numbers, equations, locked terms, and `[@ref-…]` keys verbatim;
   - Remove consecutive *Moreover / Furthermore / Additionally* paragraph starts and filler rule-of-three phrases;
   - **Verb Calibration**: Without a formal `Theorem / Lemma / Proof`, never write `prove / proves / proved` for experimental results—use `demonstrate`, `show empirically`, or `suggest`.
4. **Assembly & Deterministic Self-Check**:
   - Run `.agents/skills/manuscript-audit/scripts/check_manuscript.py <manuscript.md> --stage final` and resolve any `error` diagnostics before finishing.
