#!/usr/bin/env python3
"""Deterministic manuscript, blackboard & claim-ledger checker for Provena.

Zero external dependencies (Python 3.9+ stdlib only).
Checks:
  - Stage-aware required sections (plan / draft / final)
  - Heading level jumps (e.g. # -> ###)
  - Placeholders (待补 / TODO)
  - Duplicate figure/table captions, sequence gaps, and unreferenced captions
  - Citation keys ([@key], [cite:key], \\cite{key}) against optional BibTeX/ref list
  - Cross-section mathematical symbol/tuple drift, locked term drift, and canonical
    metric drift against MANUSCRIPT_BLACKBOARD.json (plus automatic tuple collision detection)
  - Unproved epistemic verbs (using 'prove / 证明了' on empirical results or without theorems)
  - Overclaim phrasing warnings (info-level)
  - Optional Claim-Evidence Ledger status & missing-evidence check
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
from decimal import Decimal, InvalidOperation
from pathlib import Path
from typing import Any

HEADING_RE = re.compile(r"^(#{1,6})\s+(.+?)\s*$")
CAPTION_RE = re.compile(
    r"^(?:(图|表)[ \t]*|(Figure|Table)[ \t]+)([0-9]+)(?:[：:][ \t]*|\.[ \t]+)(.+)$"
)
FIG_REF_RE = re.compile(r"(?:图[ \t]*|Figure[ \t]+|Fig\.[ \t]*)([0-9]+)")
TAB_REF_RE = re.compile(r"(?:表[ \t]*|Table[ \t]+)([0-9]+)")
CITE_AT_RE = re.compile(
    r"\[(@[A-Za-z0-9._:/-]+(?:\s*;\s*@[A-Za-z0-9._:/-]+)*)\]"
)
CITE_COLON_RE = re.compile(
    r"\[cite:([A-Za-z0-9._:/-]+(?:\s*,\s*[A-Za-z0-9._:/-]+)*)\]"
)
CITE_LATEX_RE = re.compile(
    r"\\cite[pt]?\{([A-Za-z0-9._:/-]+(?:\s*,\s*[A-Za-z0-9._:/-]+)*)\}"
)
BIB_ENTRY_RE = re.compile(r"@\w+\s*\{\s*([^,\s]+)\s*,")
EN_WORD_RE = re.compile(r"[A-Za-z0-9]+(?:[-'][A-Za-z0-9]+)*")
MATH_SPAN_RE = re.compile(r"\$\$(.+?)\$\$|\$([^$\n]+?)\$")
TUPLE_DEF_RE = re.compile(
    r"(\\(?:mathcal|mathbf|mathbb|mathrm)\{[A-Za-z]+\}|[A-Za-z])\s*=\s*\(\s*([^()=\n]{1,64}?)\s*\)"
)
NUMBER_TOKEN_RE = re.compile(r"[+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[eE][+-]?\d+)?%?")

FORMAL_PROOF_MARKER_RE = re.compile(
    r"(?:^|\b)(?:Theorem|Lemma|Proposition|Corollary|Proof)\b"
    r"|\\begin\{(?:theorem|lemma|proposition|corollary|proof)\}"
    r"|(?:定理|引理|命题|推论)\s*[0-9一二三四五六七八九十]+"
    r"|(?:^|\s|\*)证明[：:.]"
)

EMPIRICAL_PROVE_EN_RE = re.compile(
    r"\b(?:experiments?|ablations?|simulations?|empirical(?:\s+\w+)?|benchmarks?|results?|tables?|figures?|fig\.)"
    r"\s+(?:[A-Za-z0-9.-]+\s+){0,2}?(?:clearly\s+|strongly\s+|further\s+|empirically\s+|consistently\s+)?"
    r"(?:prove|proves|proved)\b",
    re.IGNORECASE,
)
EMPIRICAL_PROVE_ZH_RE = re.compile(
    r"(?:实验|消融|仿真|实证|数值结果|统计结果|对比结果|表\s*\d+|图\s*\d+)[^。；！？\n]{0,14}?(?:进一步|充分|有力|严格)?证明了?"
)
AUTHOR_PROVE_EN_RE = re.compile(
    r"\b(?:we|this\s+(?:paper|study|work|section)|our\s+(?:results?|study|work|experiments?|simulations?))"
    r"\s+(?:further\s+|empirically\s+|clearly\s+)?(?:prove|proves|proved)\s+that\b",
    re.IGNORECASE,
)
AUTHOR_PROVE_ZH_RE = re.compile(
    r"(?:本文|我们|本研究|本节)(?:通过(?:实验|仿真|实证))?(?:进一步|充分)?证明了"
)

OVERCLAIM_PATTERNS = [
    ("首次证明", "绝对化表述「首次证明」"),
    ("彻底解决", "绝对化表述「彻底解决」"),
    ("完全证明", "绝对化表述「完全证明」"),
    ("100% 有效", "绝对化表述「100% 有效」"),
    ("100%有效", "绝对化表述「100%有效」"),
    ("毫无疑问", "绝对化表述「毫无疑问」"),
    ("proves beyond doubt", "overclaim phrase 'proves beyond doubt'"),
    ("completely solves", "overclaim phrase 'completely solves'"),
    ("first to prove", "overclaim phrase 'first to prove'"),
]

SECTION_DEFS = [
    ("摘要", ("摘要", "abstract"), "", True, True, True),
    ("引言", ("引言", "绪论", "introduction"), "", True, True, True),
    ("方法或证据", ("方法", "证据", "methods", "methodology", "evidence"), "", True, True, True),
    ("结论", ("结论", "结语", "conclusion", "conclusions"), "", False, True, True),
    ("局限", ("局限", "不足", "limitations"), "", False, False, True),
    (
        "AI 使用披露",
        (
            "ai 使用披露",
            "ai使用披露",
            "ai 使用声明",
            "ai使用声明",
            "人工智能使用声明",
            "人工智能使用披露",
            "ai use disclosure",
            "ai usage disclosure",
            "artificial intelligence use disclosure",
        ),
        "未识别到对应标题。请按投稿要求核对。",
        False,
        False,
        True,
    ),
]


def parse_fence(line: str) -> tuple[str, int, str] | None:
    if len(line) < 3 or line[0] not in ("`", "~"):
        return None
    marker = line[0]
    length = 0
    while length < len(line) and line[length] == marker:
        length += 1
    if length < 3:
        return None
    return marker, length, line[length:]


def parse_caption(line: str) -> tuple[str, int] | None:
    if len(line) >= 4 and (
        (line.startswith("**") and line.endswith("**"))
        or (line.startswith("__") and line.endswith("__"))
    ):
        line = line[2:-2].strip()
    m = CAPTION_RE.match(line)
    if not m or not m.group(4).strip():
        return None
    digits = m.group(3).lstrip("0")
    if not digits or len(digits) > 5:
        return None
    num = int(digits)
    if m.group(1):
        return m.group(1), num
    return ("图" if m.group(2) == "Figure" else "表"), num


def extract_citations(line: str) -> list[str]:
    keys: list[str] = []
    for m in CITE_AT_RE.finditer(line):
        for part in m.group(1).split(";"):
            k = part.strip().lstrip("@")
            if k:
                keys.append(k)
    for m in CITE_COLON_RE.finditer(line):
        for part in m.group(1).split(","):
            k = part.strip()
            if k:
                keys.append(k)
    for m in CITE_LATEX_RE.finditer(line):
        for part in m.group(1).split(","):
            k = part.strip()
            if k:
                keys.append(k)
    return keys


def load_valid_citations(bib_path: Path | None, refs_path: Path | None) -> set[str]:
    valid: set[str] = set()
    if bib_path and bib_path.is_file():
        text = bib_path.read_text(encoding="utf-8")
        for m in BIB_ENTRY_RE.finditer(text):
            k = m.group(1).strip()
            valid.add(k)
            valid.add(k.lower())
    if refs_path and refs_path.is_file():
        for raw in refs_path.read_text(encoding="utf-8").splitlines():
            k = raw.strip().lstrip("@")
            if k and not k.startswith("#"):
                valid.add(k)
                valid.add(k.lower())
    return valid


def parse_claim_ledger(ledger_text: str) -> dict[str, Any]:
    counts = {
        "total": 0,
        "verified": 0,
        "pending": 0,
        "partial": 0,
        "refuted": 0,
        "missingEvidenceVerified": 0,
    }
    issues: list[dict[str, Any]] = []
    for lineno, raw in enumerate(ledger_text.splitlines(), start=1):
        line = raw.strip()
        if not line.startswith("|") or not line.endswith("|"):
            continue
        cells = [c.strip() for c in line.strip("|").split("|")]
        if len(cells) < 7:
            continue
        first = cells[0]
        if (
            not first
            or set(first) <= {"-", ":", " "}
            or first.lower() in ("claim id", "id", "编号")
            or first in ("待补充", "待补")
        ):
            continue
        counts["total"] += 1
        evidence = cells[2]
        status_raw = cells[6].lower()
        if any(tok in status_raw for tok in ("已推翻", "证伪", "refuted", "falsified")):
            counts["refuted"] += 1
        elif any(tok in status_raw for tok in ("部分", "partial")):
            counts["partial"] += 1
        elif any(tok in status_raw for tok in ("已证", "verified", "confirmed", "supported")):
            counts["verified"] += 1
            if not evidence or "待补" in evidence or "todo" in evidence.lower():
                counts["missingEvidenceVerified"] += 1
                issues.append(
                    {
                        "line": lineno,
                        "claimId": first,
                        "message": f"账本第 {lineno} 行主张「{first}」标记为已证，但支撑证据缺失或仍含待补标记。",
                    }
                )
        else:
            counts["pending"] += 1
    return {"counts": counts, "issues": issues}


def _normalize_math_compact(expr: str) -> str:
    return re.sub(r"\s+", "", expr.strip().strip("$"))


def _extract_math_spans(raw_line: str) -> list[str]:
    spans: list[str] = []
    for m in MATH_SPAN_RE.finditer(raw_line):
        body = m.group(1) if m.group(1) is not None else m.group(2)
        if body and body.strip():
            spans.append(body.strip())
    return spans


def _math_contains_symbol(math_expr: str, alias: str) -> bool:
    norm_alias = alias.strip().strip("$")
    if not norm_alias:
        return False
    if len(norm_alias) > 1 and not norm_alias.isalpha():
        return _normalize_math_compact(norm_alias) in _normalize_math_compact(math_expr)
    # Single-letter or pure alphabetic identifier: enforce non-identifier boundary
    # so 'N' matches '|N|', 'i \in N', '(N, E)' without matching '\mathcal{N}' or 'Node'.
    pattern = r"(?<![\\A-Za-z])" + re.escape(norm_alias) + r"(?![A-Za-z])"
    return re.search(pattern, math_expr) is not None


def _number_matches_target(token: str, target_raw: str) -> bool:
    t_str = target_raw.strip()
    c_str = token.strip()
    if not t_str or not c_str:
        return False
    t_pct = t_str.endswith("%")
    c_pct = c_str.endswith("%")
    try:
        t_val = Decimal(t_str.rstrip("%"))
        c_val = Decimal(c_str.rstrip("%"))
    except InvalidOperation:
        return t_str == c_str
    if t_pct:
        t_val = t_val / Decimal(100)
    if c_pct:
        c_val = c_val / Decimal(100)
    if c_val == t_val:
        return True
    raw_num = c_str.rstrip("%")
    if "." in raw_num and "e" not in raw_num.lower():
        decimals = len(raw_num.split(".", 1)[1]) + (2 if c_pct else 0)
        half_ulp = Decimal(1) / (Decimal(10) ** decimals) / Decimal(2)
        return abs(c_val - t_val) <= half_ulp
    return False


def _normalize_blackboard(blackboard: dict[str, Any] | None) -> dict[str, Any]:
    if not isinstance(blackboard, dict):
        return {"notation": [], "terms": [], "metrics": []}

    notation_raw = blackboard.get("notation_table") or blackboard.get("notationTable") or []
    notation_list: list[dict[str, Any]] = []
    if isinstance(notation_raw, dict):
        for sym, val in notation_raw.items():
            if isinstance(val, dict):
                entry = dict(val)
                entry.setdefault("symbol", sym)
                notation_list.append(entry)
            else:
                notation_list.append({"symbol": sym, "meaning": str(val)})
    elif isinstance(notation_raw, list):
        for item in notation_raw:
            if isinstance(item, dict) and item.get("symbol"):
                notation_list.append(item)

    terms_raw = blackboard.get("locked_terms") or blackboard.get("lockedTerms") or []
    terms_list: list[dict[str, Any]] = []
    if isinstance(terms_raw, dict):
        for canon, aliases in terms_raw.items():
            if isinstance(aliases, list):
                terms_list.append({"canonical": canon, "forbidden_aliases": aliases})
            elif isinstance(aliases, dict):
                entry = dict(aliases)
                entry.setdefault("canonical", canon)
                terms_list.append(entry)
    elif isinstance(terms_raw, list):
        for item in terms_raw:
            if isinstance(item, dict) and (item.get("canonical") or item.get("term")):
                terms_list.append(item)

    metrics_raw = blackboard.get("canonical_metrics") or blackboard.get("canonicalMetrics") or []
    metrics_list: list[dict[str, Any]] = []
    if isinstance(metrics_raw, dict):
        for key, val in metrics_raw.items():
            if isinstance(val, dict):
                entry = dict(val)
                entry.setdefault("label", entry.get("label") or key)
                metrics_list.append(entry)
            else:
                metrics_list.append({"label": key, "value": str(val)})
    elif isinstance(metrics_raw, list):
        for item in metrics_raw:
            if isinstance(item, dict) and item.get("value") is not None:
                metrics_list.append(item)

    return {"notation": notation_list, "terms": terms_list, "metrics": metrics_list}


def check_blackboard_and_cross_section_consistency(
    non_code_lines: list[tuple[int, str, str]],
    blackboard: dict[str, Any] | None,
    severity: str,
) -> tuple[list[dict[str, Any]], dict[str, int]]:
    """Checks cross-section tuple symbol collisions and MANUSCRIPT_BLACKBOARD.json locks."""
    diags: list[dict[str, Any]] = []
    bb = _normalize_blackboard(blackboard)
    counts = {"symbolDrift": 0, "termDrift": 0, "metricDrift": 0}

    # 1. Seed locked tuple definitions (e.g. G=(V,E)) from blackboard if present.
    locked_tuples: dict[str, tuple[str, str]] = {}  # lhs -> (normalized_rhs, display_origin)
    explicit_symbol_locks: list[tuple[str, str, list[str]]] = []

    for item in bb["notation"]:
        sym = str(item.get("symbol", "")).strip()
        meaning = str(item.get("meaning", "")).strip()
        aliases_raw = item.get("forbidden_aliases") or item.get("forbiddenAliases") or []
        aliases = [str(a).strip() for a in aliases_raw if str(a).strip()]
        if aliases:
            explicit_symbol_locks.append((sym, meaning, aliases))
        tm = TUPLE_DEF_RE.search(sym.strip("$"))
        if tm and "," in tm.group(2):
            lhs = _normalize_math_compact(tm.group(1))
            rhs = _normalize_math_compact(tm.group(2))
            origin = str(item.get("first_section") or item.get("firstSection") or "全稿黑板")
            locked_tuples[lhs] = (rhs, f"{origin}已锁定 {lhs}=({rhs})")

    seen_first_tuples: dict[str, tuple[str, int, str]] = {}  # lhs -> (rhs, lineno, section_title)

    for lineno, raw_line, section_title in non_code_lines:
        math_spans = _extract_math_spans(raw_line)
        # Scan math spans (and raw line for non-alphabetic TeX expressions like G=(\mathcal{N},\mathcal{L}))
        tuple_targets = math_spans if math_spans else [raw_line]
        for span in tuple_targets:
            for tm in TUPLE_DEF_RE.finditer(span):
                rhs_raw = tm.group(2)
                if "," not in rhs_raw:
                    continue
                # Filter out function calls like f(x, y) by ensuring LHS is preceded by start/space/$
                lhs = _normalize_math_compact(tm.group(1))
                rhs = _normalize_math_compact(rhs_raw)
                if lhs in locked_tuples:
                    want_rhs, origin_desc = locked_tuples[lhs]
                    if rhs != want_rhs:
                        counts["symbolDrift"] += 1
                        diags.append(
                            {
                                "line": lineno,
                                "severity": severity,
                                "rule": "blackboard_symbol_drift",
                                "message": (
                                    f"第 {lineno} 行检测到跨节符号漂移：{lhs}=({rhs}) 与{origin_desc}冲突。"
                                ),
                            }
                        )
                elif lhs in seen_first_tuples:
                    first_rhs, first_ln, first_sec = seen_first_tuples[lhs]
                    if rhs != first_rhs:
                        counts["symbolDrift"] += 1
                        sec_note = f"（{first_sec}）" if first_sec else ""
                        diags.append(
                            {
                                "line": lineno,
                                "severity": severity,
                                "rule": "blackboard_symbol_drift",
                                "message": (
                                    f"第 {lineno} 行检测到跨节符号混用：{lhs}=({rhs}) 与第 {first_ln} 行{sec_note}定义的 {lhs}=({first_rhs}) 不一致。"
                                ),
                            }
                        )
                else:
                    seen_first_tuples[lhs] = (rhs, lineno, section_title)

        # Explicit forbidden symbol aliases from MANUSCRIPT_BLACKBOARD.json
        for canon_sym, meaning, aliases in explicit_symbol_locks:
            for alias in aliases:
                hit = False
                if math_spans and any(_math_contains_symbol(sp, alias) for sp in math_spans):
                    hit = True
                elif (len(alias) > 1 and not alias.isalpha()) and (
                    _normalize_math_compact(alias) in _normalize_math_compact(raw_line)
                ):
                    hit = True
                if hit:
                    counts["symbolDrift"] += 1
                    meaning_note = f"（{meaning}）" if meaning else ""
                    diags.append(
                        {
                            "line": lineno,
                            "severity": severity,
                            "rule": "blackboard_symbol_drift",
                            "message": (
                                f"第 {lineno} 行使用了禁用/混用符号「{alias}」，全稿黑板已锁定统一使用「{canon_sym}」{meaning_note}。"
                            ),
                        }
                    )
                    break

        # Locked terminology check
        for term_entry in bb["terms"]:
            canon_term = str(term_entry.get("canonical") or term_entry.get("term") or "").strip()
            aliases_raw = term_entry.get("forbidden_aliases") or term_entry.get("forbiddenAliases") or []
            for alias in aliases_raw:
                alias_str = str(alias).strip()
                if not alias_str:
                    continue
                if alias_str.isascii() and alias_str.isalpha():
                    matched = re.search(r"\b" + re.escape(alias_str) + r"\b", raw_line, re.IGNORECASE) is not None
                else:
                    matched = alias_str in raw_line
                if matched:
                    counts["termDrift"] += 1
                    diags.append(
                        {
                            "line": lineno,
                            "severity": severity,
                            "rule": "blackboard_term_drift",
                            "message": (
                                f"第 {lineno} 行出现未统一术语「{alias_str}」，全稿黑板已锁定标准术语为「{canon_term}」。"
                            ),
                        }
                    )
                    break

        # Canonical metric drift check
        lower_line = raw_line.lower()
        for m_entry in bb["metrics"]:
            label = str(m_entry.get("label") or m_entry.get("id") or "").strip()
            val_str = str(m_entry.get("value", "")).strip()
            if not label or not val_str:
                continue
            aliases = [label] + [
                str(a).strip()
                for a in (m_entry.get("aliases") or [])
                if str(a).strip()
            ]
            if not any(a.lower() in lower_line for a in aliases):
                continue
            forb_vals = [
                str(v).strip()
                for v in (m_entry.get("forbidden_values") or m_entry.get("forbiddenValues") or [])
                if str(v).strip()
            ]
            nums_on_line = NUMBER_TOKEN_RE.findall(raw_line)
            if any(
                any(_number_matches_target(tok, fv) for tok in nums_on_line)
                for fv in forb_vals
            ):
                counts["metricDrift"] += 1
                diags.append(
                    {
                        "line": lineno,
                        "severity": severity,
                        "rule": "blackboard_metric_drift",
                        "message": (
                            f"第 {lineno} 行指标「{label}」数值与全稿黑板权威真值（{val_str}）不一致。"
                        ),
                    }
                )
            elif nums_on_line and any("." in tok or "%" in tok for tok in nums_on_line):
                # When a line explicitly reports decimal/percentage numbers alongside the locked metric label,
                # verify at least one numeric token matches the canonical blackboard value.
                if not any(_number_matches_target(tok, val_str) for tok in nums_on_line):
                    counts["metricDrift"] += 1
                    diags.append(
                        {
                            "line": lineno,
                            "severity": severity,
                            "rule": "blackboard_metric_drift",
                            "message": (
                                f"第 {lineno} 行提及权威指标「{label}」，但行内数值（{', '.join(nums_on_line[:4])}）偏离黑板真值 {val_str}。"
                            ),
                        }
                    )

    return diags, counts


def check_manuscript(
    source: str,
    stage: str = "final",
    valid_cites: set[str] | None = None,
    ledger_text: str | None = None,
    blackboard_data: dict[str, Any] | None = None,
) -> dict[str, Any]:
    stage = stage if stage in ("plan", "draft", "final") else "final"
    issue_sev = {"plan": "info", "draft": "warning", "final": "error"}[stage]
    lines = source.splitlines()
    chinese_chars = 0
    english_words = 0
    section_lines = [0] * len(SECTION_DEFS)
    placeholders: list[int] = []
    seen_captions: dict[tuple[str, int], int] = {}
    dup_captions: list[tuple[str, int, int, int]] = []
    referenced_captions: set[tuple[str, int]] = set()
    heading_jumps: list[tuple[int, int, int]] = []
    overclaims: list[tuple[int, str]] = []
    unproved_verbs: list[tuple[int, str]] = []
    matched_cites: set[str] = set()
    missing_cites: set[str] = set()
    missing_cite_hits: list[tuple[int, str]] = []
    non_code_lines: list[tuple[int, str, str]] = []

    fence_marker = ""
    fence_len = 0
    prev_heading_level = 0
    current_section_title = ""
    has_formal_proof = False

    # First quick pass to detect whether the manuscript contains any formal mathematical Theorem/Lemma/Proof.
    tmp_fm, tmp_fl = "", 0
    for raw in lines:
        stripped = raw.strip()
        fc = parse_fence(stripped)
        if fc is not None:
            mk, ln, rst = fc
            if tmp_fl == 0:
                tmp_fm, tmp_fl = mk, ln
            elif mk == tmp_fm and ln >= tmp_fl and not rst.strip():
                tmp_fm, tmp_fl = "", 0
            continue
        if tmp_fl != 0:
            continue
        if FORMAL_PROOF_MARKER_RE.search(raw):
            has_formal_proof = True
            break

    for idx, raw in enumerate(lines, start=1):
        line = raw.strip()
        fence = parse_fence(line)
        if fence is not None:
            marker, length, rest = fence
            if fence_len == 0:
                fence_marker, fence_len = marker, length
            elif marker == fence_marker and length >= fence_len and not rest.strip():
                fence_marker, fence_len = "", 0
            continue
        if fence_len != 0:
            continue

        chinese_chars += sum(1 for ch in raw if "\u4e00" <= ch <= "\u9fff")
        english_words += len(EN_WORD_RE.findall(raw))

        hm = HEADING_RE.match(line)
        if hm:
            level = len(hm.group(1))
            current_section_title = hm.group(2).strip()
            if prev_heading_level > 0 and level > prev_heading_level + 1:
                heading_jumps.append((idx, prev_heading_level, level))
            prev_heading_level = level
            if level >= 2:
                lower_title = current_section_title.lower()
                for s_idx, s_def in enumerate(SECTION_DEFS):
                    if section_lines[s_idx] == 0 and any(
                        alias in lower_title for alias in s_def[1]
                    ):
                        section_lines[s_idx] = idx

        non_code_lines.append((idx, raw, current_section_title))

        if len(placeholders) < 30 and ("待补" in line or "TODO" in line):
            placeholders.append(idx)

        if stage in ("draft", "final") and not line.startswith(">"):
            if len(overclaims) < 20:
                lower_line = line.lower()
                for needle, label in OVERCLAIM_PATTERNS:
                    if needle in lower_line:
                        overclaims.append((idx, label))
                        break

            if len(unproved_verbs) < 25:
                emp_en = EMPIRICAL_PROVE_EN_RE.search(line)
                emp_zh = EMPIRICAL_PROVE_ZH_RE.search(line)
                if emp_en:
                    unproved_verbs.append(
                        (
                            idx,
                            f"实证主语搭配了虚高动词「{emp_en.group(0)}」（实验/图表不能做数学证明，请校准为 demonstrate / show empirically / suggest）",
                        )
                    )
                elif emp_zh:
                    unproved_verbs.append(
                        (
                            idx,
                            f"实证主语搭配了虚高动词「{emp_zh.group(0)}」（无数学定理推导时请校准为「实验表明 / 实证显示 / 结果支持」）",
                        )
                    )
                elif not has_formal_proof:
                    auth_en = AUTHOR_PROVE_EN_RE.search(line)
                    auth_zh = AUTHOR_PROVE_ZH_RE.search(line)
                    if auth_en:
                        unproved_verbs.append(
                            (
                                idx,
                                f"全文未检出定理/引理推导，不宜使用「{auth_en.group(0)}」（请按证据等级降格为 demonstrate / show empirically）",
                            )
                        )
                    elif auth_zh:
                        unproved_verbs.append(
                            (
                                idx,
                                f"全文未检出定理/引理推导，不宜使用「{auth_zh.group(0)}」（请按证据等级校准为「实验表明 / 实证显示」）",
                            )
                        )

        for key in extract_citations(line):
            if valid_cites is None:
                matched_cites.add(key)
            elif key in valid_cites or key.lower() in valid_cites:
                matched_cites.add(key)
            else:
                missing_cites.add(key)
                if len(missing_cite_hits) < 40:
                    missing_cite_hits.append((idx, key))

        is_caption_line = False
        if not line.startswith(">"):
            cap = parse_caption(line)
            if cap is not None:
                is_caption_line = True
                if cap in seen_captions:
                    if len(dup_captions) < 20:
                        dup_captions.append((cap[0], cap[1], seen_captions[cap], idx))
                else:
                    seen_captions[cap] = idx

        if not is_caption_line:
            for fm in FIG_REF_RE.finditer(line):
                d = fm.group(1).lstrip("0")
                if d and len(d) <= 5:
                    referenced_captions.add(("图", int(d)))
            for tm in TAB_REF_RE.finditer(line):
                d = tm.group(1).lstrip("0")
                if d and len(d) <= 5:
                    referenced_captions.add(("表", int(d)))

    diagnostics: list[dict[str, Any]] = []
    sections: list[dict[str, Any]] = []
    for s_idx, (name, _, missing_msg, req_plan, req_draft, req_final) in enumerate(
        SECTION_DEFS
    ):
        req = {"plan": req_plan, "draft": req_draft, "final": req_final}[stage]
        ln = section_lines[s_idx]
        sections.append({"name": name, "found": ln > 0, "required": req, "line": ln})
        if ln == 0 and req:
            msg = f"{name}：{missing_msg}" if missing_msg else f"缺少「{name}」章节标题。"
            sev = "warning" if stage == "plan" else issue_sev
            diagnostics.append(
                {"line": 1, "severity": sev, "rule": "section_missing", "message": msg}
            )

    for ln in placeholders:
        diagnostics.append(
            {
                "line": ln,
                "severity": issue_sev,
                "rule": "placeholder",
                "message": f"第 {ln} 行存在待补标记（待补 / TODO）。",
            }
        )
    for kind, num, first, again in dup_captions:
        diagnostics.append(
            {
                "line": again,
                "severity": issue_sev,
                "rule": "duplicate_caption",
                "message": f"重复图表编号：{kind} {num}（初次第 {first} 行，重复第 {again} 行）。",
            }
        )
    for kind in ("图", "表"):
        nums = sorted(num for k, num in seen_captions if k == kind)
        if nums:
            expected = 1
            for n in nums:
                if n > expected:
                    missing_range = (
                        f"{expected}" if n - 1 == expected else f"{expected}–{n - 1}"
                    )
                    diagnostics.append(
                        {
                            "line": seen_captions[(kind, n)],
                            "severity": "info" if stage == "plan" else "warning",
                            "rule": "caption_sequence_gap",
                            "message": f"{kind}编号跳号：第 {seen_captions[(kind, n)]} 行出现 {kind} {n}，缺少 {kind} {missing_range}。",
                        }
                    )
                expected = n + 1
            for n in nums:
                if (kind, n) not in referenced_captions:
                    diagnostics.append(
                        {
                            "line": seen_captions[(kind, n)],
                            "severity": "info",
                            "rule": "caption_unreferenced",
                            "message": f"孤儿图表提醒：第 {seen_captions[(kind, n)]} 行定义了 {kind} {n}，但正文未检测到对应引用。",
                        }
                    )

    for ln, prev_lvl, cur_lvl in heading_jumps:
        diagnostics.append(
            {
                "line": ln,
                "severity": "info" if stage == "plan" else "warning",
                "rule": "heading_level_jump",
                "message": f"第 {ln} 行标题层级跳跃（由 H{prev_lvl} 直接跳至 H{cur_lvl}），建议保持连续层级以保证导出目录正确。",
            }
        )
    for ln, key in missing_cite_hits:
        diagnostics.append(
            {
                "line": ln,
                "severity": issue_sev,
                "rule": "citation_missing",
                "message": f"第 {ln} 行引用键「{key}」未在已核验文献清单中登记。",
            }
        )
    for ln, detail in unproved_verbs:
        diagnostics.append(
            {
                "line": ln,
                "severity": issue_sev,
                "rule": "unproved_epistemic_verb",
                "message": f"第 {ln} 行检测到虚高无证动词：{detail}。",
            }
        )
    for ln, label in overclaims:
        diagnostics.append(
            {
                "line": ln,
                "severity": "info",
                "rule": "overclaim_warning",
                "message": f"第 {ln} 行包含{label}，请核对是否已附样本与适用边界条件。",
            }
        )

    bb_diags, bb_counts = check_blackboard_and_cross_section_consistency(
        non_code_lines, blackboard_data, issue_sev
    )
    diagnostics.extend(bb_diags)

    ledger_summary = None
    if ledger_text is not None:
        ledger_summary = parse_claim_ledger(ledger_text)
        for item in ledger_summary["issues"]:
            diagnostics.append(
                {
                    "line": item["line"],
                    "severity": "warning" if stage != "final" else "error",
                    "rule": "claim_ledger_unverified",
                    "message": item["message"],
                }
            )
        if stage == "final" and ledger_summary["counts"]["pending"] > 0:
            diagnostics.append(
                {
                    "line": 1,
                    "severity": "warning",
                    "rule": "claim_ledger_pending",
                    "message": f"主张-证据账本仍有 {ledger_summary['counts']['pending']} 条「待证」主张，终稿前请核对是否已降级或补齐证据。",
                }
            )

    digest = hashlib.sha256(source.encode("utf-8")).hexdigest()
    return {
        "sourceSha256": digest,
        "stage": stage,
        "stats": {
            "chineseChars": chinese_chars,
            "englishWords": english_words,
            "totalLines": len(lines),
        },
        "sections": sections,
        "citations": {
            "matched": sorted(matched_cites),
            "missing": sorted(missing_cites),
        },
        "blackboard": bb_counts,
        "claimLedger": ledger_summary,
        "diagnostics": diagnostics,
    }


def _discover_default_blackboard(manuscript_path: Path) -> Path | None:
    candidates = [
        Path(".provena/MANUSCRIPT_BLACKBOARD.json"),
        manuscript_path.resolve().parent.parent / ".provena" / "MANUSCRIPT_BLACKBOARD.json",
    ]
    for cand in candidates:
        if cand.is_file():
            return cand
    return None


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Provena deterministic manuscript, blackboard & claim-ledger checker."
    )
    parser.add_argument("manuscript", type=Path, help="Path to Markdown manuscript")
    parser.add_argument(
        "--stage",
        choices=("plan", "draft", "final"),
        default="final",
        help="Check stage (default: final)",
    )
    parser.add_argument("--bib", type=Path, help="Optional BibTeX file of verified refs")
    parser.add_argument("--refs", type=Path, help="Optional newline-delimited ref keys")
    parser.add_argument("--ledger", type=Path, help="Optional research/claim-ledger.md")
    parser.add_argument(
        "--blackboard",
        type=Path,
        help="Optional MANUSCRIPT_BLACKBOARD.json path (auto-detected under .provena/ when present)",
    )
    parser.add_argument(
        "--no-auto-blackboard",
        action="store_true",
        help="Disable automatic .provena/MANUSCRIPT_BLACKBOARD.json discovery",
    )
    parser.add_argument("--json", action="store_true", help="Output JSON report")
    args = parser.parse_args(argv)

    source = args.manuscript.read_text(encoding="utf-8")
    valid_cites = (
        load_valid_citations(args.bib, args.refs) if (args.bib or args.refs) else None
    )
    ledger_text = args.ledger.read_text(encoding="utf-8") if args.ledger else None

    bb_path = args.blackboard
    if bb_path is None and not args.no_auto_blackboard:
        bb_path = _discover_default_blackboard(args.manuscript)
    blackboard_data = None
    if bb_path and bb_path.is_file():
        blackboard_data = json.loads(bb_path.read_text(encoding="utf-8"))

    report = check_manuscript(
        source, args.stage, valid_cites, ledger_text, blackboard_data
    )

    if args.json:
        print(json.dumps(report, ensure_ascii=False, indent=2))
    else:
        errs = sum(1 for d in report["diagnostics"] if d["severity"] == "error")
        warns = sum(1 for d in report["diagnostics"] if d["severity"] == "warning")
        infos = sum(1 for d in report["diagnostics"] if d["severity"] == "info")
        print(
            f"# 稿件确定性检查（{report['stage']}）\n"
            f"- SHA-256: `{report['sourceSha256'][:12]}`\n"
            f"- 诊断: 错误 {errs} / 警告 {warns} / 提示 {infos}\n"
            f"- 篇幅: 中文 {report['stats']['chineseChars']} 字 / 英文 {report['stats']['englishWords']} 词 / {report['stats']['totalLines']} 行"
        )
        if report["claimLedger"]:
            c = report["claimLedger"]["counts"]
            print(
                f"- 主张账本: 共 {c['total']} 条（已证 {c['verified']} / 待证 {c['pending']} / 部分 {c['partial']} / 已推翻 {c['refuted']}）"
            )
        for d in report["diagnostics"]:
            print(f"- [{d['severity']}] L{d['line']} ({d['rule']}): {d['message']}")

    has_errors = any(d["severity"] == "error" for d in report["diagnostics"])
    return 1 if has_errors else 0


if __name__ == "__main__":
    sys.exit(main())
