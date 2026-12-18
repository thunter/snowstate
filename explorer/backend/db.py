"""Query helpers and backend discovery.

A *backend* is a schema holding snowstate's tables. Its name only ever reaches
SQL after being matched against the discovered list, and is then quoted, so a
request can never choose an arbitrary identifier.
"""

from __future__ import annotations

import datetime as dt
import decimal
import json
import os
import threading
import time
from dataclasses import dataclass

import snowflake.connector

from snowflake_access import pool


class UnknownBackend(LookupError):
    pass


class NotReady(LookupError):
    pass


def _clean(v):
    if isinstance(v, (dt.datetime, dt.date)):
        return v.isoformat()
    if isinstance(v, decimal.Decimal):
        return int(v) if v == v.to_integral_value() else float(v)
    return v


def query(sql: str, params: tuple | dict | None = None) -> list[dict]:
    with pool.connection() as conn, conn.cursor(snowflake.connector.DictCursor) as cur:
        cur.execute(sql, params)
        return [{k.lower(): _clean(v) for k, v in row.items()} for row in cur.fetchall()]


def parse_variant(v):
    """VARIANT columns arrive as JSON text."""
    if isinstance(v, str):
        try:
            return json.loads(v)
        except ValueError:
            return v
    return v


def quote_ident(name: str) -> str:
    return '"' + name.replace('"', '""') + '"'


@dataclass(frozen=True)
class Backend:
    database: str
    schema: str
    ready: bool  # has every view Explorer reads (migration 0003)

    @property
    def id(self) -> str:
        return f"{self.database}.{self.schema}"

    @property
    def fq(self) -> str:
        return f"{quote_ident(self.database)}.{quote_ident(self.schema)}"


_cache: tuple[float, list[Backend]] | None = None
_lock = threading.Lock()
CACHE_SECONDS = 60


def discover(refresh: bool = False) -> list[Backend]:
    global _cache
    with _lock:
        if not refresh and _cache and time.monotonic() - _cache[0] < CACHE_SECONDS:
            return _cache[1]
    with pool.connection() as conn, conn.cursor(snowflake.connector.DictCursor) as cur:
        # Every snowstate schema has STATE_RESOURCES (migration 0001); the views
        # Explorer reads are complete from migration 0003, which adds AUDIT_EVENTS.
        cur.execute("SHOW VIEWS LIKE 'STATE_RESOURCES' IN ACCOUNT")
        bases = {(r["database_name"], r["schema_name"]) for r in cur.fetchall()}
        cur.execute("SHOW VIEWS LIKE 'AUDIT_EVENTS' IN ACCOUNT")
        migrated = {(r["database_name"], r["schema_name"]) for r in cur.fetchall()}
    found = sorted(
        (Backend(db, sch, (db, sch) in migrated) for db, sch in bases),
        key=lambda b: (not b.ready, b.id),
    )
    with _lock:
        _cache = (time.monotonic(), found)
    return found


def default_backend_id() -> str | None:
    wanted = os.environ.get("SNOWSTATE_DEFAULT_BACKEND", "").upper()
    backends = discover()
    ids = [b.id for b in backends]
    for i in ids:
        if i.upper() == wanted:
            return i
    ready = [b.id for b in backends if b.ready]
    return ready[0] if ready else (ids[0] if ids else None)


def resolve(backend_id: str | None, need_graph: bool = True) -> Backend:
    backend_id = (backend_id or default_backend_id() or "").upper()
    for refresh in (False, True):
        for b in discover(refresh=refresh):
            if b.id.upper() == backend_id:
                if need_graph and not b.ready:
                    raise NotReady(b.id)
                return b
    raise UnknownBackend(backend_id)
