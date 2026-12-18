"""Snowflake connections for this app. Server code only.

Owner's rights by default (v1): every viewer sees every state in the chosen
backend. The caller's-rights helpers are here so switching later is a call-site
change; see SNOWSTATE_RIGHTS in config.py.
"""

from __future__ import annotations

import contextlib
import os
import queue
import threading
from contextlib import contextmanager
from pathlib import Path

import snowflake.connector

TOKEN_FILE = Path("/snowflake/session/token")
CALLER_TOKEN_HEADER = "sf-context-current-user-token"
_DEPLOYED_ENV = ("SNOWFLAKE_ACCOUNT", "SNOWFLAKE_HOST", "SNOWFLAKE_DATABASE", "SNOWFLAKE_SCHEMA")
_OPTIONAL_ENV = {
    "database": "SNOWFLAKE_DATABASE",
    "schema": "SNOWFLAKE_SCHEMA",
    "protocol": "SNOWFLAKE_PROTOCOL",
    "port": "SNOWFLAKE_PORT",
}


def in_container() -> bool:
    return TOKEN_FILE.is_file()


def is_deployed() -> bool:
    """A deployed service, with a signed-in viewer on each request."""
    return in_container() and all(os.environ.get(name) for name in _DEPLOYED_ENV)


def _service_params() -> dict:
    params = {
        "authenticator": "oauth",
        "account": os.environ["SNOWFLAKE_ACCOUNT"],
        "host": os.environ["SNOWFLAKE_HOST"],
        "client_session_keep_alive": True,
    }
    params.update({k: os.environ[v] for k, v in _OPTIONAL_ENV.items() if os.environ.get(v)})
    if os.environ.get("SNOWSTATE_WAREHOUSE"):
        params["warehouse"] = os.environ["SNOWSTATE_WAREHOUSE"]
    return params


def owner_connection():
    """Owner's rights: the app's service identity in a container, your own connection locally."""
    if not in_container():
        # SNOWFLAKE_CONNECTION_NAME picks a named connection; otherwise the default one.
        name = os.environ.get("SNOWFLAKE_CONNECTION_NAME")
        return snowflake.connector.connect(connection_name=name) if name else snowflake.connector.connect()
    # The connector re-reads the token file on each connect, so token rotation is picked up.
    return snowflake.connector.connect(**_service_params(), token_file_path=str(TOKEN_FILE))


def caller_connection(headers) -> snowflake.connector.SnowflakeConnection:
    """Caller's rights: the signed-in user for this request. Raises without one; never falls back to the owner."""
    token = headers.get(CALLER_TOKEN_HEADER)
    if not token:
        raise PermissionError("No signed-in user on this request; refusing to query as the service.")
    # Serverless: the header value is the whole token.
    return snowflake.connector.connect(**_service_params(), token=token)


class OwnerPool:
    """A small pool of owner's-rights connections; every request shares the identity."""

    def __init__(self, size: int = 4) -> None:
        self._idle: queue.LifoQueue = queue.LifoQueue(maxsize=size)
        self._sem = threading.BoundedSemaphore(size)

    @contextmanager
    def connection(self):
        self._sem.acquire()
        conn = None
        try:
            try:
                conn = self._idle.get_nowait()
                if conn.is_closed():
                    conn = None
            except queue.Empty:
                pass
            conn = conn or owner_connection()
            yield conn
            self._idle.put_nowait(conn)
            conn = None
        finally:
            if conn is not None:  # an exception escaped; don't reuse a possibly broken session
                with contextlib.suppress(Exception):  # closing is best effort; the original error matters
                    conn.close()
            self._sem.release()


pool = OwnerPool(int(os.environ.get("SNOWSTATE_POOL_SIZE", "4")))
