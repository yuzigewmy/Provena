# Academic Genre Specifications (Read Only the Matching Section)

## 1. Journal & Conference Research Paper (`paper-v1`)
- Flow: Outline (Checkpoint) -> Full Manuscript -> Deterministic Structure & Blackboard Audit.
- Required sections: `Abstract`, `Introduction`, `Methods` (or `Evidence`), `Results / Analysis`, `Conclusion`, `Limitations`, `AI Use Disclosure` (per venue policy), `References`.
- Missing evidence placeholder: `TODO` followed by the exact empirical evidence required.

## 2. Humanities & Social Science Paper (`humanities-paper-v1`)
- Flow: Research Question & Historiography -> Argumentative Outline (Checkpoint) -> Sectional Drafting -> Citation & Structure Audit.
- Must separate primary archival/textual sources from secondary scholarship and maintain consistent citation formatting.

## 3. Thesis / Dissertation (`thesis-v1`)
- Flow: Degree Specification -> Table of Contents & Literature Plan (Checkpoint) -> Chapter-by-Chapter Drafting -> Abstract & Final Audit.
- Enforce contiguous heading hierarchy (`#` -> `##` -> `###`), cross-chapter symbol lock via `.provena/MANUSCRIPT_BLACKBOARD.json`, and complete Introduction–Literature–Methods–Results–Discussion–Conclusion arc.

## 4. Research Proposal (`proposal-v2`)
- Flow: Freeze Verified Literature -> Proposal Plan (Checkpoint) -> Six Core Sections -> Assembly -> Defense Q&A Preparation -> Delivery Audit.
- Default section budget: Background & Significance (15%), Related Work (20%), Objectives & Scope (15%), Methodology & Technical Route (20%), Feasibility & Novelty (15%), Timeline & Expected Outputs (15%).

## 5. Course Paper & Course Report (`course-paper-v1` / `course-report-v1`)
- Course Report must start with an explicit **Material Facts Inventory** before outline approval and drafting.

## 6. Synthesis from Existing Materials (`existing-materials-v1`)
- Flow: Material Inventory & Gap Audit -> Outline (Checkpoint) -> Evidence-Grounded Synthesis -> Delivery Audit.
- Hard line: Never extrapolate numbers absent from the uploaded notes/tables; keep unresolved gaps marked as `TODO`.
