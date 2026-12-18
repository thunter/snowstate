"""The SQL contract against a snowstate backend.

Versions are ordered by write time, never by serial: a restore copies the
old state byte for byte, serial included, so serials repeat after one.

Reads only snowstate's reader views, never a table (SPEC §14.4), so a role
holding only the reader role sees everything and no query reaches a state
body. A lock is named by LOCK_REF, a hash of its ID, never the ID itself.
Every value is bound; the only interpolation is the backend's quoted name,
which db.resolve has already matched against the discovered list.
"""

from __future__ import annotations

from db import Backend, parse_variant, query

LEVELS = ("resource", "instance")

# Audit actions worth showing on a timeline; reads are noise.
TIMELINE_ACTIONS = ("LOCK", "UNLOCK", "FORCE_UNLOCK", "RESTORE", "DELETE", "PUT")


def _in(values) -> str:
    return "(" + ",".join(["%s"] * len(values)) + ")"


def states(b: Backend) -> list[dict]:
    return query(
        f"""
        WITH inst AS (
            SELECT STATE_KEY, COUNT_IF(MODE = 'managed') AS RESOURCES, COUNT(DISTINCT RESOURCE_TYPE) AS TYPES
            FROM {b.fq}.CURRENT_INSTANCES GROUP BY 1
        ), vers AS (
            SELECT STATE_KEY, COUNT(*) AS VERSIONS FROM {b.fq}.VERSION_PROVENANCE GROUP BY 1
        )
        SELECT s.STATE_KEY, s.PROJECT, s.SERIAL, s.CURRENT_VERSION_ID, s.TF_VERSION, s.CREATED_AT, s.UPDATED_AT, s.UPDATED_BY,
               COALESCE(i.RESOURCES, 0) AS RESOURCES, COALESCE(i.TYPES, 0) AS TYPES,
               COALESCE(v.VERSIONS, 0) AS VERSIONS,
               l.LOCK_REF, l.WHO AS LOCK_WHO, l.OPERATION AS LOCK_OPERATION,
               l.ACQUIRED_AT AS LOCK_ACQUIRED_AT, l.ACQUIRED_BY AS LOCK_ACQUIRED_BY
        FROM {b.fq}.STATE_SUMMARY s
        LEFT JOIN inst i ON i.STATE_KEY = s.STATE_KEY
        LEFT JOIN vers v ON v.STATE_KEY = s.STATE_KEY
        LEFT JOIN {b.fq}.LOCK_SUMMARY l ON l.STATE_KEY = s.STATE_KEY
        WHERE s.DELETED_AT IS NULL
        ORDER BY s.STATE_KEY
        """
    )


def versions(b: Backend, keys: list[str]) -> list[dict]:
    """Every version of the given states, with how much each changed."""
    if not keys:
        return []
    rows = query(
        f"""
        SELECT STATE_KEY, VERSION_ID, SERIAL, CREATED_AT, CREATED_BY, RESTORED_FROM, IS_CURRENT,
               PROVENANCE_SOURCE, REPOSITORY_URL, COMMIT_SHA, GIT_REF, UNCOMMITTED_CHANGES, RUN_URL, MODULE_PATH
        FROM {b.fq}.VERSION_PROVENANCE
        WHERE STATE_KEY IN {_in(keys)}
        ORDER BY STATE_KEY, CREATED_AT, VERSION_ID
        """,
        tuple(keys),
    )
    stats = {r["vid"]: r for r in change_stats(b, keys)}
    for r in rows:
        s = stats.get(r["version_id"])
        r["changes"] = (
            {"added": s["added"], "removed": s["removed"], "changed": s["changed"], "total": s["total"]}
            if s
            else None  # no Inventory for this version
        )
    return rows


def change_stats(b: Backend, keys: list[str]) -> list[dict]:
    """Instances added, removed and changed by each version against the one before it."""
    return query(
        f"""
        WITH v AS (
            SELECT VERSION_ID, LAG(VERSION_ID) OVER (PARTITION BY STATE_KEY ORDER BY CREATED_AT, VERSION_ID) AS PREV_ID
            FROM {b.fq}.VERSION_PROVENANCE WHERE STATE_KEY IN {_in(keys)}
        ), n AS (
            SELECT VERSION_ID, ID, HASH(IDENTIFYING_ATTRIBUTES, PARENT_ID) AS H
            FROM {b.fq}.GRAPH_NODES_HISTORY
            WHERE LEVEL = 'instance' AND KIND = 'instance' AND STATE_KEY IN {_in(keys)}
        ), cur AS (
            SELECT v.VERSION_ID AS VID, n.ID, n.H FROM v JOIN n ON n.VERSION_ID = v.VERSION_ID
        ), prv AS (
            SELECT v.VERSION_ID AS VID, n.ID, n.H FROM v JOIN n ON n.VERSION_ID = v.PREV_ID
        ), d AS (
            SELECT COALESCE(c.VID, p.VID) AS VID, c.ID AS CID, p.ID AS PID, c.H AS CH, p.H AS PH
            FROM cur c FULL OUTER JOIN prv p ON c.VID = p.VID AND c.ID = p.ID
        )
        SELECT VID,
               COUNT_IF(PID IS NULL) AS ADDED,
               COUNT_IF(CID IS NULL) AS REMOVED,
               COUNT_IF(CID IS NOT NULL AND PID IS NOT NULL AND CH IS DISTINCT FROM PH) AS CHANGED,
               COUNT_IF(CID IS NOT NULL) AS TOTAL
        FROM d
        WHERE VID IN (SELECT VERSION_ID FROM n)
        GROUP BY VID
        """,
        tuple(keys) * 2,
    )


def audit(b: Backend, keys: list[str], limit: int = 2000) -> list[dict]:
    if not keys:
        return []
    return query(
        f"""
        SELECT EVENT_ID, EVENT_TIME, PRINCIPAL, ACTION, STATE_KEY, VERSION_ID, LOCK_REF, RESULT, HTTP_STATUS
        FROM {b.fq}.AUDIT_EVENTS
        WHERE STATE_KEY IN {_in(keys)}
          AND (ACTION IN {_in(TIMELINE_ACTIONS)} OR RESULT <> 'OK')
        ORDER BY EVENT_TIME
        LIMIT %s
        """,
        (*keys, *TIMELINE_ACTIONS, limit),
    )


def version(b: Backend, version_id: str) -> dict | None:
    rows = query(
        f"""
        SELECT * FROM (
            SELECT STATE_KEY, VERSION_ID, SERIAL, CREATED_AT, CREATED_BY, RESTORED_FROM, IS_CURRENT,
                   PROVENANCE_SOURCE, REPOSITORY_URL, COMMIT_SHA, GIT_REF, UNCOMMITTED_CHANGES, RUN_URL, MODULE_PATH,
                   LAG(VERSION_ID) OVER (PARTITION BY STATE_KEY ORDER BY CREATED_AT, VERSION_ID) AS PREVIOUS_VERSION_ID,
                   LEAD(VERSION_ID) OVER (PARTITION BY STATE_KEY ORDER BY CREATED_AT, VERSION_ID) AS NEXT_VERSION_ID
            FROM {b.fq}.VERSION_PROVENANCE
            WHERE STATE_KEY = (SELECT STATE_KEY FROM {b.fq}.VERSION_PROVENANCE WHERE VERSION_ID = %s)
        ) WHERE VERSION_ID = %s
        """,
        (version_id, version_id),
    )
    if not rows:
        return None
    v = rows[0]
    v["outputs"] = query(
        f"""
        SELECT LABEL AS NAME, TYPE FROM {b.fq}.GRAPH_NODES_HISTORY
        WHERE VERSION_ID = %s AND LEVEL = 'resource' AND KIND = 'output' ORDER BY LABEL
        """,
        (version_id,),
    )
    return v


def graph(b: Backend, version_id: str, level: str = "instance") -> dict:
    if level not in LEVELS:
        raise ValueError(level)
    nodes = query(
        f"""
        SELECT ID, LABEL, KIND, PARENT_ID, TYPE, PROVIDER, IDENTIFYING_ATTRIBUTES
        FROM {b.fq}.GRAPH_NODES_HISTORY WHERE VERSION_ID = %s AND LEVEL = %s
        """,
        (version_id, level),
    )
    for n in nodes:
        n["identifying_attributes"] = parse_variant(n["identifying_attributes"])
    edges = query(
        f"""
        SELECT SOURCE_ID, TARGET_ID, KIND, DANGLING
        FROM {b.fq}.GRAPH_EDGES_HISTORY WHERE VERSION_ID = %s AND LEVEL = %s
        """,
        (version_id, level),
    )
    return {"nodes": nodes, "edges": edges}


def estate(b: Backend) -> dict:
    """States and the remote-state reads between them."""
    nodes = query(
        f"""
        SELECT s.STATE_KEY, s.PROJECT, s.SERIAL, s.UPDATED_AT, g.STATE_KEY IS NOT NULL AS IN_GRAPH,
               l.LOCK_REF IS NOT NULL AS LOCKED
        FROM {b.fq}.STATE_SUMMARY s
        LEFT JOIN {b.fq}.GRAPH_STATES g ON g.STATE_KEY = s.STATE_KEY
        LEFT JOIN {b.fq}.LOCK_SUMMARY l ON l.STATE_KEY = s.STATE_KEY
        WHERE s.DELETED_AT IS NULL
        """
    )
    edges = query(
        f"""
        SELECT STATE_KEY AS SOURCE, TARGET_KEY AS TARGET, BACKEND, TARGET_IN_GRAPH,
               COUNT(*) AS READS, ARRAY_AGG(DISTINCT FROM_RESOURCE) AS VIA
        FROM {b.fq}.CURRENT_STATE_LINKS
        GROUP BY 1, 2, 3, 4
        """
    )
    for e in edges:
        e["via"] = parse_variant(e["via"])
    return {"nodes": nodes, "edges": edges}


def estate_graph(b: Backend, level: str = "resource") -> dict:
    """Every state's current graph on one canvas: the current-version views, one query each."""
    if level not in LEVELS:
        raise ValueError(level)
    nodes = query(
        f"""
        SELECT STATE_KEY, ID, LABEL, KIND, PARENT_ID, TYPE, PROVIDER, IDENTIFYING_ATTRIBUTES
        FROM {b.fq}.GRAPH_NODES WHERE LEVEL = %s
        """,
        (level,),
    )
    for n in nodes:
        n["identifying_attributes"] = parse_variant(n["identifying_attributes"])
    edges = query(
        f"""
        SELECT STATE_KEY, SOURCE_ID, TARGET_ID, KIND, DANGLING
        FROM {b.fq}.GRAPH_EDGES WHERE LEVEL = %s
        """,
        (level,),
    )
    return {"nodes": nodes, "edges": edges}


def inventory(b: Backend, q: str = "", limit: int = 500) -> list[dict]:
    pattern = f"%{q}%"
    rows = query(
        f"""
        SELECT STATE_KEY, PROJECT, SERIAL, ADDRESS, MODE, RESOURCE_TYPE, RESOURCE_NAME, MODULE, PROVIDER,
               INDEX_KEY, STATUS, DEPOSED, IDENTIFYING_ATTRIBUTES
        FROM {b.fq}.CURRENT_INSTANCES
        WHERE %s = '' OR ADDRESS ILIKE %s OR RESOURCE_TYPE ILIKE %s OR STATE_KEY ILIKE %s
              OR TO_VARCHAR(IDENTIFYING_ATTRIBUTES) ILIKE %s
        ORDER BY STATE_KEY, ADDRESS
        LIMIT %s
        """,
        (q, pattern, pattern, pattern, pattern, limit),
    )
    for r in rows:
        r["identifying_attributes"] = parse_variant(r["identifying_attributes"])
    return rows


def locks(b: Backend) -> list[dict]:
    return query(
        f"""
        SELECT STATE_KEY, LOCK_REF, SOURCE, OPERATION, WHO, TF_VERSION, LOCK_CREATED, ACQUIRED_AT, ACQUIRED_BY
        FROM {b.fq}.LOCK_SUMMARY ORDER BY ACQUIRED_AT
        """
    )
