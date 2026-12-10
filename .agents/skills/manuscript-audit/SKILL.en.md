---
name: manuscript-audit
description: >-
  Runs dual-track English manuscript verification combining deterministic Python
  checks (structure, citations, claim ledger, manuscript blackboard symbol/term/
  metric drift, and unproved epistemic verbs) with four-perspective isolated
  blind reviews and closed-loop finding rechecks.
---

# Dual-Track Manuscript Verification & Multi-Perspective Blind Review

This skill combines deterministic zero-dependency script auditing with heterogeneous multi-perspective peer review.

## Phase 1: Deterministic Sealed Script Verification
Always run the sealed checker before concluding drafting or revision (the host re-runs its clean master copy outside the sandbox):
```bash
python .agents/skills/manuscript-audit/scripts/check_manuscript.py <manuscript.md> --stage final [--blackboard .provena/MANUSCRIPT_BLACKBOARD.json] [--ledger research/claim-ledger.md] [--bib references.bib]
```
Checks performed:
- **Structure & Placeholders**: Required sections, contiguous heading levels (`heading_level_jump`), and unresolved `TODO` markers (`placeholder`);
- **Figures & Tables**: Duplicate numbers (`duplicate_caption`), numbering gaps (`caption_sequence_gap`), and unreferenced displays (`caption_unreferenced`);
- **Verified Citations**: Whitelist validation of `[@key]`, `[cite:key]`, and `\cite{key}` (`citation_missing`);
- **Manuscript Blackboard Consistency**: Cross-section mathematical symbol/tuple collisions (`blackboard_symbol_drift`, e.g., `$G=(V,E)$` vs `$G=(\mathcal{N},\mathcal{L})$`), terminology drift (`blackboard_term_drift`), and canonical metric drift (`blackboard_metric_drift`);
- **Epistemic Verb Calibration**: Catches unproved `prove / proves / proved` claims on empirical subjects or theorem-free manuscripts (`unproved_epistemic_verb`) plus absolute overclaims (`overclaim_warning`);
- **Claim-Evidence Ledger**: Flags `verified` claims lacking concrete evidence (`claim_ledger_unverified`).

## Phase 2: Four-Perspective Heterogeneous Blind Review
1. **Methodology & Statistics**: Baseline fairness, null-model tests, leakage guards, and prose-to-table numeric accuracy.
2. **Literature & Novelty**: Paradigm coverage, baseline currency, and citation-claim fidelity.
3. **Logic & Anti-Defensive Narrative**: Causal flow, topic-sentence sharpness, and absence of defensive filler.
4. **Red-Team Falsification**: Top 3 rival explanations or counter-examples with minimal decisive experiments.

## Phase 3: Typed Revision Tickets & Closed-Loop Recheck
- Address findings strictly according to their compiled `RevisionTicket` category (`prose_only`, `rerun_experiment`, or `update_contract_ledger`—never invent experimental numbers in prose);
- Re-verify every finding with exact line numbers and verbatim quotes (`RESOLVED`, `OPEN`, or `UNVERIFIABLE`).
