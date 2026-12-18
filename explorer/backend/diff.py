"""Structural diff of two graph versions.

snowstate keeps no attribute values, so "changed" means a node's identifying
attributes or parent moved, not a full plan diff. Node IDs (stateKey#address)
are stable across versions, which is what makes a set diff meaningful.
"""

from __future__ import annotations

import json

ADDED, REMOVED, CHANGED, UNCHANGED = "added", "removed", "changed", "unchanged"
OBJECT_KINDS = ("resource", "data source", "instance")


def _sig(node: dict) -> str:
    return json.dumps([node.get("identifying_attributes"), node.get("parent_id")], sort_keys=True, default=str)


def _edge_key(e: dict) -> tuple:
    return (e["source_id"], e["target_id"], e["kind"])


def diff(before: dict, after: dict) -> dict:
    """Union of both graphs, each node and edge tagged with a status."""
    old = {n["id"]: n for n in before["nodes"]}
    new = {n["id"]: n for n in after["nodes"]}
    nodes = []
    for nid in old.keys() | new.keys():
        o, n = old.get(nid), new.get(nid)
        if o is None:
            nodes.append({**n, "status": ADDED})
        elif n is None:
            nodes.append({**o, "status": REMOVED})
        elif _sig(o) != _sig(n):
            nodes.append(
                {
                    **n,
                    "status": CHANGED,
                    "previous": {
                        "identifying_attributes": o.get("identifying_attributes"),
                        "parent_id": o.get("parent_id"),
                    },
                }
            )
        else:
            nodes.append({**n, "status": UNCHANGED})

    # A resource whose instances changed is itself changed, so a for_each
    # resource lights up when one of its instances is replaced.
    by_id = {n["id"]: n for n in nodes}
    for n in nodes:
        if n["kind"] == "instance" and n["status"] != UNCHANGED:
            parent = by_id.get(n.get("parent_id"))
            if parent and parent["status"] == UNCHANGED:
                parent["status"] = CHANGED

    old_e = {_edge_key(e): e for e in before["edges"]}
    new_e = {_edge_key(e): e for e in after["edges"]}
    edges = [
        {**(new_e.get(k) or old_e[k]), "status": ADDED if k not in old_e else REMOVED if k not in new_e else UNCHANGED}
        for k in old_e.keys() | new_e.keys()
    ]

    summary = {s: 0 for s in (ADDED, REMOVED, CHANGED, UNCHANGED)}
    for n in nodes:
        if n["kind"] in ("resource", "data source"):
            summary[n["status"]] += 1
    edge_summary = {s: sum(1 for e in edges if e["status"] == s and e["kind"] != "contains") for s in (ADDED, REMOVED)}

    nodes.sort(key=lambda n: n["id"])
    edges.sort(key=_edge_key)
    return {"nodes": nodes, "edges": edges, "summary": {"resources": summary, "dependencies": edge_summary}}
