#!/usr/bin/env python3
"""Generate a realistic snowstate history for the Snowstate Explorer demo.

Every version is written by real `terraform apply` runs through the snowstate
sidecar (`snowstate exec`), against `terraform_data` stand-in resources, so
nothing outside Snowflake is created. Each apply carries GitHub Actions
provenance by setting the runner's environment variables, which is the same
technique snowstate's own e2e tests use.

The story: a platform team builds networks, RBAC, a data warehouse and an
ingest service across 8 states, promotes changes dev -> staging -> prod,
breaks staging and restores it, and finally leaves an abandoned lock behind.

Because the applies all happen within a few minutes, the script finishes by
writing and running `.work/backdate.sql`, which spreads the new versions (and
their audit events) over the past ~90 days. That is the only direct write to
snowstate tables, and it only ever targets the demo schema.

Usage: demo-data/generate.sh   (re-running replays the story, extending history)
"""

from __future__ import annotations

import copy
import datetime as dt
import hashlib
import json
import os
import random
import signal
import subprocess
import sys
import time
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parent
WORK = ROOT / ".work"
CONFIG = ROOT / "snowstate.yaml"
SNOWSTATE = os.environ.get("SNOWSTATE_BIN", str(ROOT.parents[1] / "bin" / "snowstate"))
CONNECTION = os.environ.get("SNOW_CONNECTION", "snowstate_dev")
SCHEMA = ""  # DATABASE.SCHEMA, set by main() from the config after check_target


def target(config: Path, env: Mapping[str, str] = os.environ) -> tuple[str, str]:
    """The database and schema snowstate will write to: the `snowflake` section
    of the config, overridden by SNOWSTATE_SNOWFLAKE__* as snowstate itself does."""
    found = {}
    section = None
    for line in config.read_text().splitlines():
        if line and not line[0].isspace():
            section = line.split(":")[0].strip()
            continue
        key, _, value = line.strip().partition(":")
        value = value.split("#")[0].strip().strip("'\"")
        if section == "snowflake" and key in ("database", "schema") and value:
            found[key] = value
    database = env.get("SNOWSTATE_SNOWFLAKE__DATABASE") or found.get("database", "")
    schema = env.get("SNOWSTATE_SNOWFLAKE__SCHEMA") or found.get("schema", "")
    return database, schema


def check_target(database: str) -> None:
    """Refuse any database not marked as demo or dev. The backdating at the end
    writes snowstate's tables directly, which must never touch a real Install."""
    words = database.upper().replace("-", "_").split("_")
    if "DEMO" not in words and "DEV" not in words:
        raise SystemExit(
            f"refusing to write demo data to {database or 'an unnamed database'}: "
            "its name must mark it as demo or dev (a DEMO or DEV word, such as TF_STATE_DEV)"
        )


# The sidecar exposes its own state URL; strip the key to get the base URL the
# remote_state data sources need, and pass the per-run secret along.
TF_WRAPPER = (
    'export TF_VAR_ss_base="${TF_HTTP_ADDRESS%%/v1/states/*}"; '
    'export TF_VAR_ss_password="$TF_HTTP_PASSWORD"; '
    'exec terraform -chdir="$STACK_DIR" "$@"'
)

REPOS = {
    "platform": "acme-corp/platform-infra",
    "data": "acme-corp/data-platform",
    "apps": "acme-corp/ingest-service",
}

# Who applied, by ref. CI applies main; humans apply their feature branches.
CI_PRINCIPAL = "SVC_TERRAFORM_CI"
HUMANS = {
    "platform": ["PRIYA.SHAH", "TOM.NGATA"],
    "data": ["MEI.CHEN", "ALEX.ROSSI"],
    "apps": ["SAM.OKAFOR"],
}

STACK_OF = {
    "platform/network": "network",
    "platform/rbac": "rbac",
    "data/warehouse": "warehouse",
    "apps/ingest": "ingest",
}

INITIAL: dict[str, dict] = {
    "platform/rbac/prod": {
        "functional_roles": ["analyst", "engineer"],
        "access_roles": ["raw_read", "curated_read"],
        "role_grants": {"analyst": ["curated_read"], "engineer": ["raw_read", "curated_read"]},
    },
    "platform/network/dev": {"env": "dev", "cidr": "10.10.0.0/16", "azs": ["a"]},
    "platform/network/staging": {"env": "staging", "cidr": "10.20.0.0/16", "azs": ["a", "b"]},
    "platform/network/prod": {"env": "prod", "cidr": "10.30.0.0/16", "azs": ["a", "b"]},
    "data/warehouse/dev": {
        "env": "dev",
        "databases": {"raw": ["landing"], "analytics": ["core"]},
        "warehouses": {"transform": "XSMALL"},
    },
    "data/warehouse/prod": {
        "env": "prod",
        "databases": {"raw": ["landing"], "analytics": ["core"]},
        "warehouses": {"transform": "SMALL"},
    },
    "apps/ingest/prod": {"sources": ["orders"], "tasks_enabled": True},
    "apps/ingest/staging": {
        "sources": ["orders"],
        "tasks_enabled": True,
        "network_key": "platform/network/staging",
        "warehouse_key": "data/warehouse/dev",
    },
}


@dataclass
class Step:
    key: str
    change: callable  # mutates the state's variables in place
    ref: str = "refs/heads/main"
    local: bool = False  # applied from a laptop: no CI provenance
    note: str = ""


@dataclass
class Restore:
    key: str
    serials_back: int  # restore the version this many versions before current
    note: str = ""


@dataclass
class AbandonLock:
    key: str
    change: callable
    note: str = ""


def noop(_v):
    pass


def add(lst_key, item):
    def f(v):
        if item not in v[lst_key]:
            v[lst_key].append(item)

    return f


def setv(k, val):
    def f(v):
        v[k] = copy.deepcopy(val)

    return f


def chain(*fs):
    def f(v):
        for g in fs:
            g(v)

    return f


def add_schema(db, schema):
    def f(v):
        v["databases"].setdefault(db, [])
        if schema not in v["databases"][db]:
            v["databases"][db].append(schema)

    return f


def add_role(fr=None, ar=None, grants=()):
    def f(v):
        if fr and fr not in v["functional_roles"]:
            v["functional_roles"].append(fr)
        if ar and ar not in v["access_roles"]:
            v["access_roles"].append(ar)
        for g_fr, g_ar in grants:
            v["role_grants"].setdefault(g_fr, [])
            if g_ar not in v["role_grants"][g_fr]:
                v["role_grants"][g_fr].append(g_ar)

    return f


def story() -> list:
    net = lambda env: f"platform/network/{env}"
    wh = lambda env: f"data/warehouse/{env}"
    rbac, ingest, ingest_stg = "platform/rbac/prod", "apps/ingest/prod", "apps/ingest/staging"

    def promote(change, ref="refs/heads/main", note=""):
        """A change rolled out staging -> prod for ingest."""
        return [Step(ingest_stg, change, ref=ref, note=note), Step(ingest, change)]

    s: list = []
    # Bootstrap, in dependency order.
    s += [Step(rbac, noop, note="bootstrap rbac")]
    s += [Step(net(e), noop, note=f"bootstrap {e} network") for e in ("dev", "staging", "prod")]
    s += [Step(wh("dev"), noop), Step(wh("prod"), noop)]
    s += [Step(ingest_stg, noop, note="first pipeline (staging)"), Step(ingest, noop, note="first pipeline")]

    # A third availability zone, promoted dev -> staging -> prod.
    s += [
        Step(net("dev"), add("azs", "c"), ref="refs/heads/feature/third-az", note="try a third AZ"),
        Step(net("staging"), add("azs", "c")),
        Step(net("prod"), add("azs", "c")),
    ]
    # RBAC grows with the data team.
    s += [
        Step(
            rbac,
            add_role(
                fr="data_scientist",
                ar="ml_read",
                grants=[("data_scientist", "ml_read"), ("data_scientist", "curated_read")],
            ),
            ref="refs/heads/feature/ds-role",
        ),
        Step(rbac, add_role(fr="loader", grants=[("loader", "raw_read")])),
    ]
    # Warehouse buildout.
    s += [
        Step(wh("dev"), add_schema("analytics", "marts"), ref="refs/heads/feature/marts"),
        Step(wh("dev"), add_schema("ml", "features"), ref="refs/heads/feature/marts"),
        Step(wh("prod"), chain(add_schema("analytics", "marts"), add_schema("ml", "features"))),
        *promote(add("sources", "customers"), ref="refs/heads/feature/customers", note="customers feed"),
        Step(wh("dev"), setv("warehouses", {"transform": "SMALL", "bi": "XSMALL"})),
        Step(wh("prod"), setv("warehouses", {"transform": "MEDIUM", "bi": "SMALL"})),
        *promote(add("sources", "events")),
    ]
    # Flow logs everywhere; NAT per AZ in prod.
    s += [
        Step(net("dev"), setv("flow_logs", True), local=True, note="laptop apply"),
        Step(net("staging"), setv("flow_logs", True)),
        Step(net("prod"), setv("flow_logs", True)),
        Step(net("prod"), setv("nat_per_az", True), ref="refs/heads/feature/ha-nat"),
    ]
    # Incident: a cleanup branch drops staging AZ b; restored, then fixed properly.
    s += [
        Step(net("staging"), setv("azs", ["a", "c"]), ref="refs/heads/fix/subnet-cleanup", note="oops"),
        Restore(net("staging"), 1, note="roll back subnet cleanup"),
        Step(net("staging"), setv("azs", ["a", "b", "c"]), note="re-converge after restore"),
    ]
    # Ingest pauses its tasks during a vendor outage, then resumes.
    s += [
        Step(ingest, setv("tasks_enabled", False), ref="refs/heads/hotfix/pause-tasks", note="vendor outage"),
        Step(ingest_stg, setv("tasks_enabled", False), ref="refs/heads/hotfix/pause-tasks"),
        Step(ingest, setv("tasks_enabled", True)),
        Step(ingest_stg, setv("tasks_enabled", True)),
        *promote(add("sources", "payments"), ref="refs/heads/feature/payments"),
        Step(
            rbac,
            add_role(fr="auditor", ar="audit_read", grants=[("auditor", "audit_read"), ("auditor", "curated_read")]),
        ),
        Step(wh("dev"), add_schema("raw", "vendor_feeds"), local=True),
        Step(wh("prod"), add_schema("raw", "vendor_feeds")),
        *promote(add("sources", "inventory")),
        Step(net("dev"), setv("azs", ["a", "b", "c"]), ref="refs/heads/feature/dev-parity"),
    ]
    # A quarter of steady growth: more roles, schemas and feeds.
    s += [
        Step(rbac, add_role(ar="marts_read", grants=[("analyst", "marts_read"), ("data_scientist", "marts_read")])),
        Step(wh("dev"), add_schema("analytics", "finance"), ref="refs/heads/feature/finance-mart"),
        Step(wh("prod"), add_schema("analytics", "finance")),
        *promote(add("sources", "refunds"), ref="refs/heads/feature/refunds"),
        Step(net("staging"), setv("nat_per_az", True)),
        Step(
            rbac,
            add_role(fr="reverse_etl", ar="marts_read", grants=[("reverse_etl", "marts_read")]),
            ref="refs/heads/feature/reverse-etl",
        ),
        Step(wh("dev"), add_schema("ml", "training"), local=True),
        Step(wh("dev"), add_schema("ml", "inference")),
        Step(wh("prod"), chain(add_schema("ml", "training"), add_schema("ml", "inference"))),
        *promote(add("sources", "shipments")),
        Step(
            wh("prod"),
            setv("warehouses", {"transform": "LARGE", "bi": "SMALL", "ml": "MEDIUM"}),
            ref="refs/heads/feature/ml-warehouse",
            note="scale up for ML",
        ),
        Step(wh("dev"), setv("warehouses", {"transform": "SMALL", "bi": "XSMALL", "ml": "XSMALL"})),
        Step(rbac, add_role(fr="ml_engineer", grants=[("ml_engineer", "ml_read"), ("ml_engineer", "raw_read")])),
        *promote(add("sources", "clickstream"), ref="refs/heads/feature/clickstream"),
        Step(net("prod"), add("azs", "d"), ref="refs/heads/feature/fourth-az", note="capacity"),
        Step(net("staging"), add("azs", "d")),
        Step(wh("prod"), add_schema("raw", "clickstream")),
        Step(wh("dev"), add_schema("raw", "clickstream")),
        Step(
            rbac,
            add_role(
                ar="clickstream_read", grants=[("data_scientist", "clickstream_read"), ("analyst", "clickstream_read")]
            ),
        ),
        *promote(setv("tasks_enabled", False), ref="refs/heads/chore/maintenance", note="maintenance window"),
        *promote(setv("tasks_enabled", True)),
        Step(net("dev"), setv("flow_logs", False), local=True, note="cost saving in dev"),
    ]
    # Last: a backfill killed mid-apply leaves its lock behind.
    s += [AbandonLock(ingest, setv("backfill", True), note="backfill killed mid-apply")]
    return s


# ---------------------------------------------------------------------------


def slug(key: str) -> str:
    return key.replace("/", "__")


def stack_dir(key: str) -> Path:
    return ROOT / "stacks" / STACK_OF[key.rsplit("/", 1)[0]]


def snow_sql(sql: str) -> list[dict]:
    out = subprocess.run(
        ["snow", "sql", "-c", CONNECTION, "--format", "json", "-q", sql],
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    data = json.loads(out)
    # Multiple statements return a list of lists; a single one, a list of rows.
    return data[-1] if data and isinstance(data[0], list) else data


def snow_sql_file(path: Path) -> None:
    subprocess.run(["snow", "sql", "-c", CONNECTION, "-f", str(path)], check=True)


def existing_versions() -> set[str]:
    try:
        rows = snow_sql(f"SELECT VERSION_ID FROM {SCHEMA}.STATE_VERSIONS")
    except subprocess.CalledProcessError:
        return set()
    return {r["VERSION_ID"] for r in rows}


class Runner:
    def __init__(self) -> None:
        self.vars = copy.deepcopy(INITIAL)
        self.run_id = 7_100_000_000 + int(time.time()) % 1_000_000
        self.initialised: set[str] = set()
        self.events: list[dict] = []  # what happened, in order, for backdating

    def env(self, key: str, step: Step | None) -> dict:
        e = {k: v for k, v in os.environ.items() if not k.startswith("GITHUB_")}
        e.update(
            STACK_DIR=str(stack_dir(key)),
            TF_DATA_DIR=str(WORK / slug(key) / "tfdata"),
            TF_IN_AUTOMATION="1",
        )
        if step is not None and not step.local:
            project = key.split("/", 1)[0]
            self.run_id += random.randint(3, 40)
            sha = hashlib.sha1(f"{key}-{self.run_id}".encode()).hexdigest()
            e.update(
                GITHUB_ACTIONS="true",
                GITHUB_SERVER_URL="https://github.com",
                GITHUB_REPOSITORY=REPOS[project],
                GITHUB_WORKFLOW="terraform-apply",
                GITHUB_JOB=f"apply-{key.rsplit('/', 1)[1]}",
                GITHUB_RUN_ID=str(self.run_id),
                GITHUB_RUN_ATTEMPT="1",
                GITHUB_ACTOR="github-actions[bot]",
                GITHUB_SHA=sha,
                GITHUB_REF=step.ref,
                GITHUB_STEP_SUMMARY=str(WORK / "summary.md"),
            )
        return e

    def tf(self, key: str, step: Step | None, *args: str, popen: bool = False):
        cmd = [SNOWSTATE, "--config", str(CONFIG), "exec", "--key", key, "--", "sh", "-c", TF_WRAPPER, "sh", *args]
        if popen:
            return subprocess.Popen(
                cmd,
                env=self.env(key, step),
                cwd=ROOT,
                start_new_session=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.STDOUT,
            )
        subprocess.run(
            cmd,
            env=self.env(key, step),
            cwd=ROOT,
            check=True,
            stdout=subprocess.DEVNULL if not os.environ.get("VERBOSE") else None,
        )

    def ensure_init(self, key: str) -> None:
        if key in self.initialised:
            return
        (WORK / slug(key)).mkdir(parents=True, exist_ok=True)
        self.tf(key, None, "init", "-input=false", "-reconfigure")
        self.initialised.add(key)

    def var_file(self, key: str) -> str:
        p = WORK / slug(key) / "vars.json"
        p.write_text(json.dumps(self.vars[key], indent=2))
        return str(p)

    def apply(self, step: Step) -> None:
        self.ensure_init(step.key)
        step.change(self.vars[step.key])
        self.tf(step.key, step, "apply", "-auto-approve", "-input=false", f"-var-file={self.var_file(step.key)}")
        project = step.key.split("/", 1)[0]
        actor = CI_PRINCIPAL if step.ref == "refs/heads/main" and not step.local else random.choice(HUMANS[project])
        self.record(step.key, actor)

    def record(self, key: str, actor: str) -> None:
        # Read the newest version back: an apply with no changes writes none.
        # Key on VERSION_ID, not serial: a restore repeats an earlier serial.
        rows = snow_sql(
            f"SELECT VERSION_ID FROM {SCHEMA}.STATE_VERSIONS WHERE STATE_KEY = '{key}' ORDER BY VERSION_ID DESC LIMIT 1"
        )
        vid = rows[0]["VERSION_ID"] if rows else None
        if vid and not any(e["version_id"] == vid for e in self.events):
            self.events.append({"key": key, "version_id": vid, "actor": actor})

    def restore(self, r: Restore) -> None:
        rows = snow_sql(
            f"SELECT VERSION_ID FROM {SCHEMA}.STATE_VERSIONS WHERE STATE_KEY = '{r.key}' "
            f"ORDER BY VERSION_ID DESC LIMIT 1 OFFSET {r.serials_back}"
        )
        subprocess.run(
            [SNOWSTATE, "--config", str(CONFIG), "state", "restore", r.key, "--version", rows[0]["VERSION_ID"]],
            check=True,
            cwd=ROOT,
        )
        self.record(r.key, random.choice(HUMANS["platform"]))

    def abandon(self, a: AbandonLock) -> None:
        self.ensure_init(a.key)
        a.change(self.vars[a.key])
        proc = self.tf(
            a.key,
            Step(a.key, noop, ref="refs/heads/main"),
            "apply",
            "-auto-approve",
            "-input=false",
            f"-var-file={self.var_file(a.key)}",
            popen=True,
        )
        deadline = time.time() + 90
        while time.time() < deadline:
            time.sleep(3)
            if snow_sql(f"SELECT COUNT(*) AS N FROM {SCHEMA}.LOCKS WHERE STATE_KEY = '{a.key}'")[0]["N"]:
                break
        time.sleep(5)  # let terraform get into the slow provisioner
        os.killpg(proc.pid, signal.SIGKILL)
        proc.wait()
        self.vars[a.key]["backfill"] = False
        print(f"  left lock on {a.key}")

    def release_stale_locks(self) -> None:
        try:
            rows = snow_sql(f"SELECT STATE_KEY FROM {SCHEMA}.LOCKS")
        except subprocess.CalledProcessError:
            return
        for r in rows:
            subprocess.run(
                [SNOWSTATE, "--config", str(CONFIG), "lock", "release", r["STATE_KEY"], "--force"], check=True, cwd=ROOT
            )


def write_backdate(before: set[str], events: list[dict]) -> Path:
    """Spread this run's new versions over time, keeping their order."""
    rows = snow_sql(
        f"SELECT MAX(CREATED_AT) AS T FROM {SCHEMA}.STATE_VERSIONS "
        f"WHERE CREATED_AT < DATEADD(hour, -2, CURRENT_TIMESTAMP())"
    )
    now = dt.datetime.now(dt.UTC)
    start = now - dt.timedelta(days=90)
    if rows and rows[0]["T"]:
        start = max(start, dt.datetime.fromisoformat(str(rows[0]["T"])).astimezone(dt.UTC))
    end = now - dt.timedelta(hours=3)

    # Assign each event a working-hours timestamp, evenly spaced with jitter.
    span = (end - start).total_seconds()
    events = [e for e in events if e["version_id"] not in before]
    times = []
    for i in range(len(events)):
        t = start + dt.timedelta(seconds=span * (i + 1) / (len(events) + 1))
        # NZ working hours, expressed in UTC.
        t = t.replace(
            hour=random.choice([20, 21, 22, 23, 0, 1, 2, 3, 4]),
            minute=random.randint(0, 59),
            second=random.randint(0, 59),
        )
        times.append(min(t, end))
    times.sort()
    schedule = [(e["version_id"], t.isoformat(), e["actor"]) for e, t in zip(events, times)]

    values = ",\n  ".join(f"('{v}', '{t}'::TIMESTAMP_TZ, '{a}')" for v, t, a in schedule)
    sql = f"""-- Generated by story.py: spread demo versions over time. Demo schema only.
USE SCHEMA {SCHEMA};
CREATE OR REPLACE TEMPORARY TABLE DEMO_SCHEDULE (VERSION_ID VARCHAR, TS TIMESTAMP_TZ, ACTOR VARCHAR) AS
SELECT * FROM VALUES
  {values};

-- Audit events move with the version they belong to (same lock or version).
UPDATE AUDIT_LOG a SET EVENT_TIME = DATEADD(millisecond, DATEDIFF(millisecond, v.CREATED_AT, s.TS), a.EVENT_TIME),
                       PRINCIPAL = s.ACTOR
FROM STATE_VERSIONS v JOIN DEMO_SCHEDULE s ON s.VERSION_ID = v.VERSION_ID
WHERE a.STATE_KEY = v.STATE_KEY
  AND (a.VERSION_ID = v.VERSION_ID OR (v.LOCK_ID IS NOT NULL AND a.LOCK_ID = v.LOCK_ID));

UPDATE STATE_VERSIONS v SET CREATED_AT = s.TS, CREATED_BY = s.ACTOR
FROM DEMO_SCHEDULE s WHERE s.VERSION_ID = v.VERSION_ID;

UPDATE STATES st SET CREATED_AT = x.FIRST_AT, UPDATED_AT = x.LAST_AT, UPDATED_BY = x.LAST_BY
FROM (SELECT STATE_KEY, MIN(CREATED_AT) AS FIRST_AT, MAX(CREATED_AT) AS LAST_AT,
             MAX_BY(CREATED_BY, CREATED_AT) AS LAST_BY
      FROM STATE_VERSIONS GROUP BY 1) x
WHERE x.STATE_KEY = st.STATE_KEY;

-- The abandoned lock looks like it was left this afternoon.
UPDATE LOCKS SET ACQUIRED_AT = DATEADD(minute, -170, CURRENT_TIMESTAMP()),
                 LOCK_CREATED = DATEADD(minute, -170, CURRENT_TIMESTAMP()),
                 ACQUIRED_BY = 'SAM.OKAFOR';
UPDATE AUDIT_LOG a SET EVENT_TIME = DATEADD(minute, -170, CURRENT_TIMESTAMP()), PRINCIPAL = 'SAM.OKAFOR'
FROM LOCKS l WHERE a.LOCK_ID = l.LOCK_ID;
"""
    path = WORK / "backdate.sql"
    path.write_text(sql)
    return path


def main() -> int:
    database, schema = target(CONFIG)
    check_target(database)
    global SCHEMA
    SCHEMA = f"{database}.{schema}"
    random.seed(os.environ.get("DEMO_SEED", "snowstate"))
    WORK.mkdir(exist_ok=True)
    print(f"Migrating {SCHEMA} ...")
    subprocess.run([SNOWSTATE, "--config", str(CONFIG), "migrate"], check=True, cwd=ROOT)

    runner = Runner()
    runner.release_stale_locks()
    before = existing_versions()
    steps = story()
    for i, st in enumerate(steps, 1):
        label = getattr(st, "note", "") or ""
        print(f"[{i:2}/{len(steps)}] {type(st).__name__.lower():12} {st.key:28} {label}")
        if isinstance(st, Step):
            runner.apply(st)
        elif isinstance(st, Restore):
            runner.restore(st)
        else:
            runner.abandon(st)

    print("Backdating ...")
    snow_sql_file(write_backdate(before, runner.events))
    print("Done.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
