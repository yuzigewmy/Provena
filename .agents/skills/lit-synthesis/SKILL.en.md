---
name: lit-synthesis
description: >-
  Guides PaSa-style two-stage deep literature search (Crawler -> Selector),
  three-library quorum citation discovery, and critique-matrix literature review
  synthesis in English without citation fabrication or claim-abstract mismatch.
---

# Two-Stage Deep Search & Literature Critique Synthesis

This skill combines `PaSa`-style two-stage scholarly search with Provena's critique-matrix synthesis and post-sandbox 3-library (2/3 quorum) verification.

## Execution Steps
1. **Two-Stage Deep Search (`Crawler -> Selector`, when web search is enabled)**:
   - **Stage A (Breadth Crawler)**: Query complementary keyword formulations and traverse forward/backward citation links around foundational papers;
   - **Stage B (Relevance Selector)**: Inspect actual abstracts against the project's research contract, discard tangential hits, and write high-relevance new candidates to `out/discovered-citations.json` (never guess a DOI from memory):
     ```json
     [
       {
         "doi": "10.1103/PhysRevLett.92.114102",
         "title": "Exact paper title",
         "claimContext": "Exact assertion in the manuscript supported by this citation"
       }
     ]
     ```
   - Post-sandbox gate checks concurrently query **Crossref + OpenAlex + Semantic Scholar (plus arXiv)** requiring a 2/3 metadata match (`>= 0.85` title/author similarity) AND **abstract-claim semantic alignment**.
2. **Critique Matrix Construction**: Extract *Problem / Methodological Regime / Data & Assumptions / Core Finding / Structural Limitation* for each verified work in `.provena/verified-sources.json`.
3. **Paradigm & Controversy Clustering (Checkpoint)**:
   - Organize `##` sections by **mechanistic paradigm or unresolved tension** rather than chronological author-by-author summaries.
4. **Drafting & Deterministic Verification**:
   - Ground every comparative claim in verified citation keys whose actual abstracts entail the stated claim;
   - Run `.agents/skills/manuscript-audit/scripts/check_manuscript.py` before delivery.
