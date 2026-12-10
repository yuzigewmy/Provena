#!/usr/bin/env python3
"""Deterministic manuscript & claim-ledger checker aligned with Provena paper_check.go.

Zero external dependencies (Python 3.9+ stdlib only).
Checks:
  - Stage-aware required sections (plan / draft / final)
  - Heading level jumps (e.g. # -> ###)
  - Placeholders (待补 / TODO)
  - Duplicate figure/table captions, sequence gaps, and unreferenced captions
  - Citation keys ([@key], [cite:key], \\cite{key}) against optional BibTeX/ref list
  - Overclaim phrasing warnings (info-level)
  - Optional Claim-Evidence Ledger status & missing-evidence check
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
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
OVERCLAIM_PATTERNS = [
    ("首次证明", "绝对化表述「首次证明」"),
    ("彻底解决", "绝对化表述「彻底解决」"),
    ("完全证明", "绝对化表述「完全证明」"),
    ("100% 有效", "绝对化表述「100% 有效」"),
    ("100%有效", "绝对化表述「100%有效」"),
    ("毫无疑问", "绝对化表述「毫无疑问」"),
    ("毋庸置疑", "绝对化表述「毋庸置疑」"),
    ("proves beyond doubt", "overclaim phrase 'proves beyond doubt'"),
    ("completely solves", "overclaim phrase 'completely solves'"),
    ("first to prove", "overclaim phrase 'first to prove'"),
]

AI_TELL_PATTERNS = [
    ("在当今快速发展的", "典型 AI 模板起手式「在当今快速发展的」"),
    ("值得注意的是，", "高频 AI 过渡套话「值得注意的是」"),
    ("delve into", "AI-tell cliche 'delve into'"),
    ("it is worth noting that", "AI-tell filler 'it is worth noting that'"),
    ("in today's rapidly evolving", "AI-tell opener 'in today's rapidly evolving'"),
    ("rich tapestry", "AI-tell metaphor 'rich tapestry'"),
    ("groundbreaking paradigm", "ungrounded hype 'groundbreaking paradigm'"),
]

PROVE_VERB_RE = re.compile(r"\b(?:proves|proved|proving)\s+that\b", re.IGNORECASE)
NUMBER_TOKEN_RE = re.compile(r"[+-]?(?:\d+(?:\.\d+)?|\.\d+)%?")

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


def check_blackboard_consistency(
    lines: list[str], blackboard: dict[str, Any], stage: str
) -> list[dict[str, Any]]:
    """Checks manuscript lines against .provena/MANUSCRIPT_BLACKBOARD.json:
    - notation_table: flags conflicting alias symbols for a locked notation entry
    - locked_terms: flags forbidden/deprecated term variants
    - canonical_metrics: flags numeric drift when a locked metric label appears with a mismatched value
    """
    diags: list[dict[str, Any]] = []
    sev = "warning" if stage != "final" else "error"

    notations = blackboard.get("notation_table") or blackboard.get("notationTable") or []
    locked_terms = blackboard.get("locked_terms") or blackboard.get("lockedTerms") or []
    metrics = blackboard.get("canonical_metrics") or blackboard.get("canonicalMetrics") or []

    fence_marker = ""
    fence_len = 0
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
        if fence_len != 0 or not line:
            continue

        # 1. Notation alias drift check
        for entry in notations:
            if not isinstance(entry, dict):
                continue
            canonical = str(entry.get("symbol", "")).strip()
            aliases = entry.get("forbidden_aliases") or entry.get("forbiddenAliases") or []
            meaning = str(entry.get("meaning", "")).strip()
            for alias in aliases:
                alias_s = str(alias).strip()
                if not alias_s or alias_s == canonical:
                    continue
                if re.search(rf"(?<![A-Za-z0-9_]){re.escape(alias_s)}(?![A-Za-z0-9_])", line):
                    diags.append(
                        {
                            "line": idx,
                            "severity": sev,
                            "rule": "blackboard_notation_drift",
                            "message": f"第 {idx} 行使用了与全稿黑板冲突的符号「{alias_s}」，「{meaning or canonical}」已锁定为「{canonical}」。",
                        }
                    )

        # 2. Locked term variant check
        lower_line = line.lower()
        for entry in locked_terms:
            if not isinstance(entry, dict):
                continue
            canonical = str(entry.get("canonical", "")).strip()
            variants = entry.get("forbidden_variants") or entry.get("forbiddenVariants") or []
            for var in variants:
                var_s = str(var).strip()
                if var_s and var_s.lower() != canonical.lower() and var_s.lower() in lower_line:
                    diags.append(
                        {
                            "line": idx,
                            "severity": "warning",
                            "rule": "blackboard_term_drift",
                            "message": f"第 {idx} 行出现了非标准术语变体「{var_s}」，全稿黑板已锁定统一使用「{canonical}」。",
                        }
                    )

        # 3. Canonical metric drift check
        for entry in metrics:
            if not isinstance(entry, dict):
                continue
            label = str(entry.get("label", "")).strip()
            expected = str(entry.get("value", "")).strip()
            if not label or not expected:
                continue
            if label.lower() in lower_line:
                nums = NUMBER_TOKEN_RE.findall(line)
                if nums and expected not in nums:
                    diags.append(
                        {
                            "line": idx,
                            "severity": sev,
                            "rule": "blackboard_metric_drift",
                            "message": f"第 {idx} 行提及黑板指标「{label}」，但行内数值 {nums} 未包含权威真值「{expected}」。",
                        }
                    )
        if len(diags) >= 40:
            break
    return diags


def check_manuscript(
    source: str,
    stage: str = "final",
    valid_cites: set[str] | None = None,
    ledger_text: str | None = None,
    blackboard: dict[str, Any] | None = None,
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
    ai_tells: list[tuple[int, str]] = []
    matched_cites: set[str] = set()
    missing_cites: set[str] = set()
    missing_cite_hits: list[tuple[int, str]] = []

    fence_marker = ""
    fence_len = 0
    prev_heading_level = 0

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
            if prev_heading_level > 0 and level > prev_heading_level + 1:
                heading_jumps.append((idx, prev_heading_level, level))
            prev_heading_level = level
            if level >= 2:
                lower_title = hm.group(2).lower()
                for s_idx, s_def in enumerate(SECTION_DEFS):
                    if section_lines[s_idx] == 0 and any(
                        alias in lower_title for alias in s_def[1]
                    ):
                        section_lines[s_idx] = idx

        if len(placeholders) < 30 and ("待补" in line or "TODO" in line):
            placeholders.append(idx)

        if stage in ("draft", "final") and len(overclaims) < 20:
            lower_line = line.lower()
            for needle, label in OVERCLAIM_PATTERNS:
                if needle in lower_line:
                    overclaims.append((idx, label))
                    break
            else:
                if PROVE_VERB_RE.search(line) and "theorem" not in lower_line and "proof" not in lower_line:
                    overclaims.append((idx, "unsupported verb 'proves that' (prefer 'demonstrates' / 'shows empirically')"))

        if stage in ("draft", "final") and len(ai_tells) < 20:
            lower_line = line.lower()
            for needle, label in AI_TELL_PATTERNS:
                if needle in lower_line:
                    ai_tells.append((idx, label))
                    break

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
    for ln, label in overclaims:
        diagnostics.append(
            {
                "line": ln,
                "severity": "info",
                "rule": "overclaim_warning",
                "message": f"第 {ln} 行包含{label}，请核对是否已附样本与适用边界条件。",
            }
        )
    for ln, label in ai_tells:
        diagnostics.append(
            {
                "line": ln,
                "severity": "info",
                "rule": "ai_tell_warning",
                "message": f"第 {ln} 行检出{label}，建议锁证去 AI 味精炼表述。",
            }
        )
    if blackboard is not None:
        diagnostics.extend(check_blackboard_consistency(lines, blackboard, stage))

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
        "claimLedger": ledger_summary,
        "diagnostics": diagnostics,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Provena deterministic manuscript & claim-ledger checker."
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
        help="Optional .provena/MANUSCRIPT_BLACKBOARD.json for notation/term/metric drift checks",
    )
    parser.add_argument("--json", action="store_true", help="Output JSON report")
    args = parser.parse_args(argv)

    source = args.manuscript.read_text(encoding="utf-8")
    valid_cites = (
        load_valid_citations(args.bib, args.refs) if (args.bib or args.refs) else None
    )
    ledger_text = args.ledger.read_text(encoding="utf-8") if args.ledger else None
    blackboard = (
        json.loads(args.blackboard.read_text(encoding="utf-8"))
        if args.blackboard and args.blackboard.is_file()
        else None
    )
    report = check_manuscript(source, args.stage, valid_cites, ledger_text, blackboard)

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
