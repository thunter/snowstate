"""Running Explorer locally (SPEC §14.4): your own browser sign-in, your own
role, and a server only this computer can reach."""

import sys
import tomllib
from pathlib import Path

import pytest
from fastapi.testclient import TestClient

EXPLORER = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(EXPLORER))

import db
import local
import main
import snowflake_access


def test_it_listens_on_localhost_only():
    args = local.parse_args(["--account", "ORG-ACCT", "--user", "ME"])
    assert local.server_config(args)["host"] == "127.0.0.1"


def test_there_is_no_option_to_listen_elsewhere():
    with pytest.raises(SystemExit):
        local.parse_args(["--account", "ORG-ACCT", "--host", "0.0.0.0"])


def test_it_signs_in_on_snowflakes_own_page_in_your_browser():
    # Snowflake's built-in OAuth for local applications: no SSO needed.
    args = local.parse_args(["--account", "ORG-ACCT", "--user", "ME", "--role", "ANALYST", "--warehouse", "WH"])
    params = snowflake_access.local_params(local.connection_env(args))
    assert params == {
        "account": "ORG-ACCT",
        "user": "ME",
        "role": "ANALYST",
        "warehouse": "WH",
        "authenticator": "OAUTH_AUTHORIZATION_CODE",
        "client_store_temporary_credential": True,
    }


def test_an_account_with_sso_can_sign_in_through_its_identity_provider():
    args = local.parse_args(["--account", "ORG-ACCT", "--sso"])
    assert snowflake_access.local_params(local.connection_env(args))["authenticator"] == "externalbrowser"


def test_it_opens_one_connection_so_you_sign_in_once():
    local.apply_env(local.parse_args(["--account", "ORG-ACCT"]), {})
    assert snowflake_access.pool.size == 1


def test_role_and_warehouse_are_optional():
    args = local.parse_args(["--account", "ORG-ACCT", "--user", "ME"])
    params = snowflake_access.local_params(local.connection_env(args))
    assert "role" not in params and "warehouse" not in params


def test_an_account_is_required():
    with pytest.raises(SystemExit):
        local.parse_args(["--user", "ME"])


def test_a_role_that_sees_no_backend_is_told_which_grant_is_missing(monkeypatch):
    monkeypatch.setattr(db, "discover", lambda refresh=False: [])
    monkeypatch.setattr(db, "default_backend_id", lambda: None)
    monkeypatch.setattr(db, "query", lambda sql, params=None: [{"r": "ANALYST"}])
    body = TestClient(main.app).get("/api/backends").json()
    assert body["backends"] == []
    assert "ANALYST" in body["hint"]
    assert "<DB>_READER" in body["hint"]


def test_uv_installs_what_sar_installs():
    project = tomllib.loads((EXPLORER / "pyproject.toml").read_text())["project"]
    sar = [line.strip() for line in (EXPLORER / "backend" / "requirements.txt").read_text().splitlines()]
    # Locally the connector also gets keyring, so a restart reuses your sign-in.
    local_deps = [d.replace("[secure-local-storage]", "") for d in project["dependencies"]]
    assert sorted(local_deps) == sorted(r for r in sar if r and not r.startswith("#"))


def test_settings_left_in_the_shell_from_an_earlier_run_are_cleared():
    environ = {"SNOWSTATE_EXPLORER_ROLE": "OLD_ROLE", "SNOWSTATE_EXPLORER_SSO": "1", "HOME": "/h"}
    local.apply_env(local.parse_args(["--account", "ORG-ACCT"]), environ)
    assert environ == {"SNOWSTATE_EXPLORER_ACCOUNT": "ORG-ACCT", "HOME": "/h"}


def test_another_site_cannot_reach_it_through_a_rebound_name():
    client = TestClient(local.guard(main.app), base_url="http://evil.example:8080")
    assert client.get("/healthz").status_code == 400
    for host in ("127.0.0.1:8080", "localhost:8080"):
        assert TestClient(local.guard(main.app), base_url=f"http://{host}").get("/healthz").status_code == 200


def test_a_backend_the_role_cannot_see_names_the_grant(monkeypatch):
    def hidden(_backend):
        raise db.UnknownBackend("DB.BACKEND")

    monkeypatch.setattr(db, "resolve", hidden)
    detail = TestClient(main.app).get("/api/states?backend=DB.BACKEND").json()["detail"]
    assert "DB.BACKEND" in detail and "<DB>_READER" in detail


def test_a_backend_without_explorer_views_may_lack_a_grant_or_a_migration(monkeypatch):
    def not_ready(_backend):
        raise db.NotReady("DB.BACKEND")

    monkeypatch.setattr(db, "resolve", not_ready)
    detail = TestClient(main.app).get("/api/states?backend=DB.BACKEND").json()["detail"]
    assert "migrate" in detail and "<DB>_READER" in detail


def test_a_snowflake_error_is_logged_with_its_cause(monkeypatch, caplog):
    import snowflake.connector

    def failed(_backend):
        raise snowflake.connector.errors.DatabaseError(msg="sign-in failed", errno=390190)

    monkeypatch.setattr(db, "resolve", failed)
    TestClient(main.app, raise_server_exceptions=False).get("/api/states")
    assert any(r.exc_info and r.exc_info[1].errno == 390190 for r in caplog.records)


def test_an_object_the_role_cannot_read_names_the_grant(monkeypatch):
    import snowflake.connector

    def denied(_backend):
        raise snowflake.connector.errors.ProgrammingError(msg="no", errno=2003)

    monkeypatch.setattr(db, "resolve", denied)
    detail = TestClient(main.app, raise_server_exceptions=False).get("/api/states").json()["detail"]
    assert "<DB>_READER" in detail
