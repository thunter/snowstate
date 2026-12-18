"""Unit tests for the structural diff; no Snowflake needed."""

from diff import diff


def node(id, kind="resource", parent=None, attrs=None):
    return {
        "id": id,
        "label": id,
        "kind": kind,
        "parent_id": parent,
        "type": None,
        "provider": None,
        "identifying_attributes": attrs,
    }


def edge(s, t, kind="dependency"):
    return {"source_id": s, "target_id": t, "kind": kind, "dangling": False}


def test_added_removed_changed_unchanged():
    before = {"nodes": [node("s#a"), node("s#b", attrs={"name": "B"}), node("s#c")], "edges": [edge("s#a", "s#c")]}
    after = {"nodes": [node("s#a"), node("s#b", attrs={"name": "B2"}), node("s#d")], "edges": [edge("s#a", "s#d")]}
    d = diff(before, after)
    status = {n["id"]: n["status"] for n in d["nodes"]}
    assert status == {"s#a": "unchanged", "s#b": "changed", "s#c": "removed", "s#d": "added"}
    assert d["summary"]["resources"] == {"added": 1, "removed": 1, "changed": 1, "unchanged": 1}
    assert d["summary"]["dependencies"] == {"added": 1, "removed": 1}
    changed = next(n for n in d["nodes"] if n["id"] == "s#b")
    assert changed["previous"]["identifying_attributes"] == {"name": "B"}


def test_instance_change_marks_parent_resource_changed():
    r = node("s#r")
    before = {"nodes": [r, node('s#r["a"]#instance', "instance", "s#r")], "edges": []}
    after = {
        "nodes": [r, node('s#r["a"]#instance', "instance", "s#r"), node('s#r["b"]#instance', "instance", "s#r")],
        "edges": [],
    }
    d = diff(before, after)
    assert {n["id"]: n["status"] for n in d["nodes"]}["s#r"] == "changed"
    assert d["summary"]["resources"]["changed"] == 1


def test_first_version_is_all_added():
    after = {"nodes": [node("s", "state"), node("s#x", parent="s")], "edges": [edge("s", "s#x", "contains")]}
    d = diff({"nodes": [], "edges": []}, after)
    assert all(n["status"] == "added" for n in d["nodes"])
    assert d["summary"]["dependencies"] == {"added": 0, "removed": 0}  # contains edges don't count


def test_identical_versions_have_no_changes():
    g = {"nodes": [node("s#a"), node("s#b")], "edges": [edge("s#a", "s#b")]}
    d = diff(g, g)
    assert d["summary"]["resources"]["unchanged"] == 2
    assert all(e["status"] == "unchanged" for e in d["edges"])
