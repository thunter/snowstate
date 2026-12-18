"""API tests against the real snowstate backends (no mocks).

Skipped unless SNOWFLAKE_CONNECTION_NAME names a snow CLI connection (for
example snowstate_dev). Needs the demo data from demo-data/generate.sh in TF_STATE_DEV.DEMO_BACKEND.
"""

import os
import re

import pytest
from fastapi.testclient import TestClient

import main

pytestmark = pytest.mark.skipif(
    not os.environ.get("SNOWFLAKE_CONNECTION_NAME"),
    reason="needs real Snowflake: set SNOWFLAKE_CONNECTION_NAME to a snow CLI connection",
)

DEMO = "TF_STATE_DEV.DEMO_BACKEND"
SAMPLE = "TF_STATE_DEV.SAMPLE_BACKEND"
OLD = "TF_STATE_PLAY.BACKEND"

c = TestClient(main.app)


def get(path, **params):
    r = c.get(path, params=params)
    assert r.status_code == 200, r.text
    return r.json()


@pytest.fixture(scope="module")
def demo_states():
    return {s["state_key"]: s for s in get("/api/states", backend=DEMO)["states"]}


def test_backends_lists_ready_and_old():
    ids = {b["id"]: b["ready"] for b in get("/api/backends")["backends"]}
    assert ids[DEMO] is True and ids[SAMPLE] is True
    assert ids.get(OLD) is False


def test_old_backend_is_flagged_not_broken():
    r = c.get("/api/states", params={"backend": OLD})
    assert r.status_code == 409
    assert "migration 0003" in r.json()["detail"]


@pytest.mark.parametrize("bad", ["X.Y; DROP TABLE STATES", 'TF_STATE_DEV."DEMO_BACKEND"', "INFORMATION_SCHEMA.TABLES"])
def test_unknown_backend_identifiers_are_rejected(bad):
    assert c.get("/api/states", params={"backend": bad}).status_code == 404


def test_demo_has_eight_states_across_three_projects(demo_states):
    assert len(demo_states) == 8
    assert {s["project"] for s in demo_states.values()} == {"platform", "data", "apps"}


def test_timeline_versions_ordered_with_change_stats(demo_states):
    keys = [k for k in demo_states if k.startswith("platform/network/")]
    t = get("/api/timeline", backend=DEMO, keys=",".join(keys))
    assert {v["state_key"] for v in t["versions"]} == set(keys)
    for k in keys:
        times = [v["created_at"] for v in t["versions"] if v["state_key"] == k]
        assert times == sorted(times)  # write order; serials can repeat after a restore
    first = next(v for v in t["versions"] if v["state_key"] == "platform/network/dev")
    assert first["changes"]["added"] == first["changes"]["total"] > 0


def test_provenance_from_ci(demo_states):
    t = get("/api/timeline", backend=DEMO, keys="platform/rbac/prod")
    ci = [v for v in t["versions"] if v["provenance_source"] == "github-actions"]
    assert ci, "demo applies carry GitHub Actions provenance"
    assert all(v["run_url"].startswith("https://github.com/acme-corp/") for v in ci)


def test_restore_is_visible():
    t = get("/api/timeline", backend=DEMO, keys="platform/network/staging")
    restores = [v for v in t["versions"] if v["restored_from"]]
    assert len(restores) >= 1
    ids = {v["version_id"] for v in t["versions"]}
    assert restores[0]["restored_from"] in ids


def test_abandoned_lock(demo_states):
    assert re.fullmatch(r"[0-9a-f]{64}", demo_states["apps/ingest/prod"]["lock_ref"]), (
        "a lock is named by a hash, not its ID"
    )
    locks = get("/api/locks", backend=DEMO)["locks"]
    assert [l["state_key"] for l in locks] == ["apps/ingest/prod"]


def test_diff_third_az_adds_subnets():
    t = get("/api/timeline", backend=DEMO, keys="platform/network/prod")
    vs = t["versions"]
    # The prod change that added AZ "c": a version that added instances and removed none.
    grow = next(v for v in vs[1:] if v["changes"] and v["changes"]["added"] >= 3 and v["changes"]["removed"] == 0)
    v = get(f"/api/versions/{grow['version_id']}", backend=DEMO)
    d = get("/api/diff", backend=DEMO, to=grow["version_id"], **{"from": v["previous_version_id"]})
    added = {n["id"] for n in d["nodes"] if n["status"] == "added"}
    assert any('private_subnet["c"]' in i for i in added)
    assert d["summary"]["resources"]["changed"] >= 1  # the for_each resource that gained an instance


def test_estate_links_cross_state_reads():
    e = get("/api/estate", backend=DEMO)
    pairs = {(x["source"], x["target"]) for x in e["edges"]}
    assert ("apps/ingest/prod", "platform/network/prod") in pairs
    assert ("apps/ingest/prod", "data/warehouse/prod") in pairs
    assert ("data/warehouse/prod", "platform/rbac/prod") in pairs
    assert all(x["target_in_graph"] for x in e["edges"])


def test_inventory_search():
    rows = get("/api/inventory", backend=DEMO, q="nat_gateway")["rows"]
    assert rows and all("nat_gateway" in r["address"] for r in rows)


def test_graph_levels():
    vid = get("/api/timeline", backend=SAMPLE, keys="sample/snowflake/dev")["versions"][-1]["version_id"]
    res = get("/api/graph", backend=SAMPLE, version=vid, level="resource")
    inst = get("/api/graph", backend=SAMPLE, version=vid, level="instance")
    assert len(inst["nodes"]) >= len(res["nodes"]) > 0
    assert c.get("/api/graph", params={"backend": SAMPLE, "version": vid, "level": "bogus"}).status_code == 422


def test_versions_follow_write_order_even_when_serials_repeat():
    # A restore copies the old state, serial included, so serials repeat after it.
    vs = get("/api/timeline", backend=DEMO, keys="platform/network/staging")["versions"]
    times = [v["created_at"] for v in vs]
    assert times == sorted(times)
    serials = [v["serial"] for v in vs]
    assert len(serials) != len(set(serials)), "the demo restore repeats a serial"
    restore = next(v for v in vs if v["restored_from"])
    detail = get(f"/api/versions/{restore['version_id']}", backend=DEMO)
    prev = vs[vs.index(restore) - 1]
    assert detail["previous_version_id"] == prev["version_id"]


def test_estate_graph_covers_every_current_state(demo_states):
    g = get("/api/estate/graph", backend=DEMO)
    state_nodes = {n["id"] for n in g["nodes"] if n["kind"] == "state"}
    assert state_nodes == set(demo_states)
    ids = {n["id"] for n in g["nodes"]}
    reads = [e for e in g["edges"] if e["kind"] == "reads state"]
    # Cross-state reads land on the target state's own node, which is on the canvas.
    assert reads and all(e["target_id"] in state_nodes for e in reads)
    assert all(e["source_id"] in ids for e in g["edges"])
    assert all(s["current_version_id"] for s in demo_states.values())
    inst = get("/api/estate/graph", backend=DEMO, level="instance")
    assert len(inst["nodes"]) > len(g["nodes"])
