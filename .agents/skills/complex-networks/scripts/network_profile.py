#!/usr/bin/env python3
"""Zero-dependency Complex Networks edge-list profiler for Provena.

Computes reproducible SHA-256-pinned network metadata from .csv/.tsv/.edgelist files:
  - Raw file SHA-256 digest & line count
  - Node count N, edge count E (raw rows, self-loops, duplicate edges, effective unique edges)
  - Density, average degree <k>, max degree k_max, degree heterogeneity <k^2>/<k>
  - Connected components count (weakly connected if directed) & LCC size / ratio
  - Exact or sampled average local clustering coefficient & global transitivity

Python 3.9+ standard library only.
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import random
import sys
from collections import defaultdict, deque
from pathlib import Path
from typing import Any


def detect_delimiter(sample_lines: list[str], forced: str | None) -> str | None:
    if forced:
        return "\t" if forced == "\\t" else forced
    for line in sample_lines:
        stripped = line.strip()
        if not stripped or stripped.startswith("#") or stripped.startswith("%"):
            continue
        if "," in stripped:
            return ","
        if "\t" in stripped:
            return "\t"
        if ";" in stripped:
            return ";"
        return None  # whitespace split
    return None


def parse_edge_file(
    path: Path,
    directed: bool = False,
    delimiter: str | None = None,
    skip_header: bool = False,
    src_col: int = 0,
    dst_col: int = 1,
) -> dict[str, Any]:
    raw_bytes = path.read_bytes()
    digest = hashlib.sha256(raw_bytes).hexdigest()
    text = raw_bytes.decode("utf-8", errors="replace")
    lines = text.splitlines()

    delim = detect_delimiter(lines[:50], delimiter)
    adj_undirected: dict[str, set[str]] = defaultdict(set)
    out_adj: dict[str, set[str]] = defaultdict(set)
    in_adj: dict[str, set[str]] = defaultdict(set)
    nodes: set[str] = set()

    total_rows = 0
    skipped_rows = 0
    self_loops = 0
    duplicate_edges = 0
    seen_edges: set[tuple[str, str]] = set()
    header_skipped = False

    for raw in lines:
        stripped = raw.strip()
        if not stripped or stripped.startswith("#") or stripped.startswith("%"):
            continue
        if delim is None:
            parts = stripped.split()
        else:
            parts = next(csv.reader([stripped], delimiter=delim))
            parts = [p.strip() for p in parts]

        if skip_header and not header_skipped:
            header_skipped = True
            continue

        if len(parts) <= max(src_col, dst_col):
            skipped_rows += 1
            continue

        u, v = parts[src_col], parts[dst_col]
        if not u or not v:
            skipped_rows += 1
            continue

        total_rows += 1
        nodes.add(u)
        nodes.add(v)

        if u == v:
            self_loops += 1
            continue

        edge_key = (u, v) if directed else (u, v) if u <= v else (v, u)
        if edge_key in seen_edges:
            duplicate_edges += 1
            continue
        seen_edges.add(edge_key)

        adj_undirected[u].add(v)
        adj_undirected[v].add(u)
        if directed:
            out_adj[u].add(v)
            in_adj[v].add(u)

    n = len(nodes)
    e = len(seen_edges)
    if n <= 1:
        density = 0.0
    elif directed:
        density = e / (n * (n - 1))
    else:
        density = (2.0 * e) / (n * (n - 1))

    # Degree stats (undirected projection for general summary; directed out/in also recorded)
    degrees = [len(adj_undirected[node]) for node in nodes]
    avg_deg = (sum(degrees) / n) if n > 0 else 0.0
    max_deg = max(degrees) if degrees else 0
    min_deg = min(degrees) if degrees else 0
    mean_k2 = (sum(k * k for k in degrees) / n) if n > 0 else 0.0
    heterogeneity = (mean_k2 / avg_deg) if avg_deg > 0 else 0.0

    # Connected components (weakly connected for directed graphs)
    visited: set[str] = set()
    comp_sizes: list[int] = []
    for node in nodes:
        if node in visited:
            continue
        size = 0
        q: deque[str] = deque([node])
        visited.add(node)
        while q:
            cur = q.popleft()
            size += 1
            for nbr in adj_undirected[cur]:
                if nbr not in visited:
                    visited.add(nbr)
                    q.append(nbr)
        comp_sizes.append(size)

    comp_sizes.sort(reverse=True)
    lcc_nodes = comp_sizes[0] if comp_sizes else 0
    lcc_ratio = (lcc_nodes / n) if n > 0 else 0.0
    isolated_nodes = sum(1 for k in degrees if k == 0)

    # Local clustering & transitivity (exact up to 5000 nodes, deterministic sampled above)
    sorted_nodes = sorted(nodes)
    clustering_exact = n <= 5000
    if clustering_exact:
        eval_nodes = sorted_nodes
    else:
        rng = random.Random(2026)
        eval_nodes = rng.sample(sorted_nodes, 2000)

    local_c_sum = 0.0
    triangles_3x = 0
    wedges = 0
    for node in eval_nodes:
        nbrs = adj_undirected[node]
        k = len(nbrs)
        if k < 2:
            continue
        possible = k * (k - 1) // 2
        wedges += possible
        links = 0
        nbr_list = list(nbrs)
        for i, a in enumerate(nbr_list):
            adj_a = adj_undirected[a]
            for b in nbr_list[i + 1 :]:
                if b in adj_a:
                    links += 1
        triangles_3x += links
        local_c_sum += links / possible

    avg_clustering = (local_c_sum / len(eval_nodes)) if eval_nodes else 0.0
    transitivity = (triangles_3x / wedges) if wedges > 0 else 0.0

    result: dict[str, Any] = {
        "file": str(path),
        "sha256": digest,
        "directed": directed,
        "rawEdgeRows": total_rows,
        "skippedRows": skipped_rows,
        "selfLoopsRemoved": self_loops,
        "duplicateEdgesRemoved": duplicate_edges,
        "nodes": n,
        "edges": e,
        "density": round(density, 8),
        "avgDegree": round(avg_deg, 6),
        "minDegree": min_deg,
        "maxDegree": max_deg,
        "degreeHeterogeneity": round(heterogeneity, 6),
        "isolatedNodes": isolated_nodes,
        "connectedComponents": len(comp_sizes),
        "lccNodes": lcc_nodes,
        "lccRatio": round(lcc_ratio, 6),
        "avgLocalClustering": round(avg_clustering, 6),
        "globalTransitivity": round(transitivity, 6),
        "clusteringExact": clustering_exact,
    }
    if directed:
        out_degs = [len(out_adj[node]) for node in nodes]
        in_degs = [len(in_adj[node]) for node in nodes]
        result["avgOutDegree"] = round((sum(out_degs) / n) if n > 0 else 0.0, 6)
        result["maxOutDegree"] = max(out_degs) if out_degs else 0
        result["maxInDegree"] = max(in_degs) if in_degs else 0
    return result


def format_markdown(stats: dict[str, Any]) -> str:
    mode = "有向图（Directed）" if stats["directed"] else "无向图（Undirected）"
    clust_note = "精确计算" if stats["clusteringExact"] else "固定种子抽样估计（2000 节点）"
    lines = [
        "# 复杂网络边表体检报告",
        "",
        f"- 原件路径：`{stats['file']}`",
        f"- 原件 SHA-256：`{stats['sha256']}`",
        f"- 图类型：{mode}",
        f"- 清洗记录：原始有效边行 {stats['rawEdgeRows']} · 剔除自环 {stats['selfLoopsRemoved']} · 剔除重边 {stats['duplicateEdgesRemoved']} · 跳过非法行 {stats['skippedRows']}",
        "",
        "| 指标 | 数值 |",
        "| --- | ---: |",
        f"| 节点数 $N$ | {stats['nodes']} |",
        f"| 有效边数 $E$ | {stats['edges']} |",
        f"| 网络密度 $\\rho$ | {stats['density']} |",
        f"| 平均度 $\\langle k \\rangle$ | {stats['avgDegree']} |",
        f"| 最大度 $k_{{\\max}}$ / 最小度 $k_{{\\min}}$ | {stats['maxDegree']} / {stats['minDegree']} |",
        f"| 度异质性 $\\langle k^2 \\rangle / \\langle k \\rangle$ | {stats['degreeHeterogeneity']} |",
        f"| 孤立节点数 | {stats['isolatedNodes']} |",
        f"| 连通分量数（有向为弱连通） | {stats['connectedComponents']} |",
        f"| 最大连通片（LCC）节点数与占比 | {stats['lccNodes']} ({stats['lccRatio'] * 100:.2f}%) |",
        f"| 平均局部聚类系数 $C$（{clust_note}） | {stats['avgLocalClustering']} |",
        f"| 全局传递性（Transitivity） | {stats['globalTransitivity']} |",
    ]
    if stats["directed"]:
        lines.append(
            f"| 平均出度 / 最大出度 / 最大入度 | {stats['avgOutDegree']} / {stats['maxOutDegree']} / {stats['maxInDegree']} |"
        )
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Compute reproducible SHA-256-pinned Complex Networks metadata from edge lists."
    )
    parser.add_argument("edge_file", type=Path, help="Path to edge-list (.csv/.tsv/.edgelist/.txt)")
    parser.add_argument("--directed", action="store_true", help="Treat edges as directed")
    parser.add_argument("--delimiter", type=str, default=None, help="Column delimiter (auto-detected if omitted)")
    parser.add_argument("--skip-header", action="store_true", help="Skip the first non-comment row")
    parser.add_argument("--src-col", type=int, default=0, help="Source node column index (default: 0)")
    parser.add_argument("--dst-col", type=int, default=1, help="Target node column index (default: 1)")
    parser.add_argument("--json", action="store_true", help="Output JSON instead of Markdown")
    args = parser.parse_args(argv)

    stats = parse_edge_file(
        args.edge_file,
        directed=args.directed,
        delimiter=args.delimiter,
        skip_header=args.skip_header,
        src_col=args.src_col,
        dst_col=args.dst_col,
    )
    if args.json:
        print(json.dumps(stats, ensure_ascii=False, indent=2))
    else:
        print(format_markdown(stats))
    return 0


if __name__ == "__main__":
    sys.exit(main())
