"""Explorer reads views only (SPEC §14.4): no table, so a role holding only the
reader role sees every screen, and no query can reach a state body."""

import re
from pathlib import Path

BACKEND = Path(__file__).resolve().parents[1]

# The views a reader is granted: every view the migrations in
# pkg/snowstate/store/snowflake/migrations create. Keep in step with them.
READER_VIEWS = {
    "STATE_RESOURCES",
    "VERSION_PROVENANCE",
    "CURRENT_INSTANCES",
    "CURRENT_OUTPUTS",
    "GRAPH_STATES",
    "CURRENT_STATE_LINKS",
    "GRAPH_NODES_HISTORY",
    "GRAPH_EDGES_HISTORY",
    "GRAPH_NODES",
    "GRAPH_EDGES",
    "STATE_SUMMARY",
    "LOCK_SUMMARY",
    "AUDIT_EVENTS",
}


def sources():
    return {p.name: p.read_text() for p in BACKEND.glob("*.py")}


def test_every_object_queried_is_a_reader_view():
    named = set()
    for text in sources().values():
        named |= set(re.findall(r"\{b\.fq\}\.([A-Z_]+)", text))
    assert named, "found no queries; has the {b.fq}.<VIEW> pattern changed?"
    assert named <= READER_VIEWS, f"not reader views: {sorted(named - READER_VIEWS)}"


def test_every_query_names_its_objects_through_the_backend():
    # So the check above sees every object: a FROM or JOIN on anything else
    # must be a CTE defined in the same query.
    for name, text in sources().items():
        for target in re.findall(r"(?<!DISTINCT )\b(?:FROM|JOIN)\s+([^\s()]+)", text):
            assert target.startswith("{b.fq}.") or re.fullmatch(r"[a-z_]+", target), f"{name}: FROM/JOIN {target}"


def test_backends_are_found_through_views_not_tables():
    for name, text in sources().items():
        assert "SHOW TABLES" not in text, name
