"""Snowstate Explorer API. Read-only, owner's rights.

Serves the built frontend from ../frontend/dist and a small JSON API under
/api. Plain `def` routes so FastAPI runs the blocking connector in its thread
pool.
"""

from __future__ import annotations

import logging
import os
from pathlib import Path

import snowflake.connector
from fastapi import FastAPI, HTTPException, Query
from fastapi.responses import FileResponse, JSONResponse
from fastapi.staticfiles import StaticFiles

import db
import queries
from diff import diff

log = logging.getLogger("snowstate_ui")
logging.basicConfig(level=os.environ.get("LOG_LEVEL", "INFO"))

app = FastAPI(title="Snowstate Explorer", docs_url="/api/docs", openapi_url="/api/openapi.json")

DIST = Path(__file__).resolve().parent.parent / "frontend" / "dist"
MAX_KEYS = 50


@app.exception_handler(db.UnknownBackend)
def _unknown(_req, exc):
    return JSONResponse(
        {
            "detail": f"Unknown backend {exc}, or this role can't see it: it needs that Install's reader role, <DB>_READER."
        },
        status_code=404,
    )


@app.exception_handler(db.NotReady)
def _not_ready(_req, exc):
    return JSONResponse(
        {
            "detail": f"Backend {exc} has no Explorer views this role can read: run snowstate migrate (migration "
            "0003), or grant the role that Install's reader role, <DB>_READER."
        },
        status_code=409,
    )


@app.exception_handler(snowflake.connector.errors.Error)
def _snowflake(_req, exc):
    # Log the detail; send a plain message, never Snowflake's text, which can quote SQL.
    log.error("snowflake error %s", getattr(exc, "errno", None), exc_info=exc)
    errno = getattr(exc, "errno", None)
    msg = (
        "This role can't read that object: it needs the Install's reader role, <DB>_READER."
        if errno == 2003
        else "Snowflake query failed."
    )
    return JSONResponse({"detail": msg, "errno": errno}, status_code=502)


def _keys(keys: str) -> list[str]:
    out = [k for k in (s.strip() for s in keys.split(",")) if k]
    if len(out) > MAX_KEYS:
        raise HTTPException(400, f"At most {MAX_KEYS} states at once.")
    return out


@app.get("/healthz")
def healthz():
    return {"ok": True}


@app.get("/api/backends")
def backends(refresh: bool = False):
    found = db.discover(refresh=refresh)
    body = {
        "default": db.default_backend_id(),
        "backends": [{"id": b.id, "database": b.database, "schema": b.schema, "ready": b.ready} for b in found],
    }
    if not found:
        role = db.query("SELECT CURRENT_ROLE() AS R")[0]["r"]
        body["hint"] = (
            f"Role {role} can see no snowstate backend. Ask for an Install's reader role, <DB>_READER, "
            "which grants USAGE on the backend's schema and SELECT on its views."
        )
    return body


@app.get("/api/states")
def states(backend: str | None = None):
    b = db.resolve(backend)
    return {"backend": b.id, "states": queries.states(b)}


@app.get("/api/timeline")
def timeline(keys: str, backend: str | None = None):
    b = db.resolve(backend)
    ks = _keys(keys)
    return {
        "backend": b.id,
        "versions": queries.versions(b, ks),
        "events": queries.audit(b, ks),
        "locks": [l for l in queries.locks(b) if l["state_key"] in ks],
    }


@app.get("/api/versions/{version_id}")
def version(version_id: str, backend: str | None = None):
    b = db.resolve(backend)
    v = queries.version(b, version_id)
    if v is None:
        raise HTTPException(404, "No such version.")
    return v


@app.get("/api/graph")
def graph(version: str, backend: str | None = None, level: str = Query("instance", pattern="^(resource|instance)$")):
    return queries.graph(db.resolve(backend), version, level)


@app.get("/api/diff")
def graph_diff(
    to: str,
    backend: str | None = None,
    from_: str | None = Query(None, alias="from"),
    level: str = Query("instance", pattern="^(resource|instance)$"),
):
    """Diff `to` against `from`, or against nothing (everything added) when `from` is absent."""
    b = db.resolve(backend)
    after = queries.graph(b, to, level)
    before = queries.graph(b, from_, level) if from_ else {"nodes": [], "edges": []}
    return {"from": from_, "to": to, **diff(before, after)}


@app.get("/api/estate")
def estate(backend: str | None = None):
    return queries.estate(db.resolve(backend))


@app.get("/api/estate/graph")
def estate_graph(backend: str | None = None, level: str = Query("resource", pattern="^(resource|instance)$")):
    return queries.estate_graph(db.resolve(backend), level)


@app.get("/api/inventory")
def inventory(backend: str | None = None, q: str = "", limit: int = Query(500, ge=1, le=2000)):
    return {"rows": queries.inventory(db.resolve(backend), q, limit)}


@app.get("/api/locks")
def locks(backend: str | None = None):
    return {"locks": queries.locks(db.resolve(backend))}


@app.get("/api/whoami")
def whoami():
    row = db.query("SELECT CURRENT_USER() AS U, CURRENT_ROLE() AS R, CURRENT_ACCOUNT() AS A")[0]
    return {"user": row["u"], "role": row["r"], "account": row["a"]}


# --- frontend ---------------------------------------------------------------
if DIST.is_dir():
    app.mount("/assets", StaticFiles(directory=DIST / "assets"), name="assets")

    @app.get("/{path:path}", include_in_schema=False)
    def spa(path: str):
        target = (DIST / path).resolve()
        if path and target.is_file() and DIST in target.parents:
            return FileResponse(target)
        return FileResponse(DIST / "index.html")
