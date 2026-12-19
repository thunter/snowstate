# Snowstate Explorer

A read-only web UI for [snowstate](../README.md), the Terraform/OpenTofu
state backend that stores state in Snowflake. It runs as a Snowflake App
Runtime (SAR) app: users sign in with their Snowflake login (SSO), and the app
reads the backend's tables and views with its own role.

- **Timeline.** Pick a state, or a whole prefix to see every workspace as a
  swimlane. Each dot is a version:
  - size shows how much it changed
  - colour shows the kind (CI apply, branch apply, local apply, restore, first version)
  - a hollow dot is a branch apply
  - an arc runs from a restore back to the version it restored
  - a pulsing bar shows a lock that is still held

  Audit events (locks with no write, force-unlocks, failures) are an overlay
  you can toggle.
- **Version panel.** Shows provenance (commit, ref, CI run, uncommitted-changes
  warning), the structural changes against the previous or any chosen
  version, and an ELK-laid-out resource graph coloured by diff.
- **Estate map.** Every state, linked by its `terraform_remote_state` reads.
- **Inventory.** Search every object deployed now.

"Changed" means structural change: objects added or removed, or whose
identifying attributes or dependencies changed. snowstate never stores
attribute values, so the app can't show a full plan diff, and it never reads
state bodies.

## Authority

Explorer is part of the snowstate repo. The root `SPEC.md` (§14.4, milestone M10)
and ADR 0001 describe its design, `GLOSSARY.md` defines its terms, and
`pkg/snowstate/store/snowflake/migrations/*.sql` define the views it reads.
Where this README and those disagree, they win.

## Layout

| Path | What |
|---|---|
| `backend/` | FastAPI app: `queries.py` is the SQL contract against snowstate's views; `diff.py` is the structural diff; it also serves `frontend/dist` |
| `frontend/` | React + TypeScript + Vite. Graphs use Cytoscape.js + ELK; the timeline uses D3 |
| `demo-data/` | `generate.sh` builds a realistic 8-state history in `TF_STATE_DEV.DEMO_BACKEND` |
| `sql/00_accountadmin_setup.sql` | One-off setup, run once as ACCOUNTADMIN: the app owner role, schema, read grants and build EAI |
| `app.yml` | SAR manifest (v2, Python, serverless) |

## Backends

The header picker lists every snowstate schema whose views the role can see.
Explorer reads views only, never a table, so a role holding an Install's
`<DB>_READER` role is enough. Schemas that predate migration 0003 (the Explorer
views) are listed but flagged "needs migration 0003"; `snowstate migrate` fixes
that.
The default is `SNOWSTATE_DEFAULT_BACKEND` in `app.yml`.

## Run it on your computer

```bash
cd explorer
uv run local.py --account ORG-ACCOUNT --user YOU [--role ROLE] [--warehouse WH]
```

Then open http://127.0.0.1:8080. Your browser opens once to sign you in on Snowflake's own login page, and Explorer
reads as you, with your own role, so it shows every snowstate backend that role can see. A role that sees none gets a
message naming the grant it needs: an Install's reader role, `<DB>_READER`.

- **Sign-in:** by default Snowflake's built-in OAuth for local applications (`SNOWFLAKE$LOCAL_APPLICATION`), which
  needs no SSO. Snowflake is still rolling that integration out; if your account lacks it,
  `SHOW SECURITY INTEGRATIONS LIKE 'SNOWFLAKE$LOCAL_APPLICATION'` returns nothing. If your account signs in through an
  SSO identity provider, add `--sso` to use it instead (`externalbrowser`).
- **Requirements:** Python 3.13 or later and [`uv`](https://docs.astral.sh/uv/). The first run also builds the UI, which
  needs Node.js 22 or later and npm.
- **Local only:** Explorer listens on `127.0.0.1` and has no option to listen anywhere else. This is the only way to run
  it outside Snowflake; there is no container image, because browser sign-in needs the browser on the same machine. To
  share Explorer, deploy it on SAR (`snowstate install --explorer`).
- **One connection:** each connection would need its own browser sign-in, so local Explorer uses one, and requests take
  turns. Tokens are cached, so a restart doesn't ask you to sign in again until they expire; they are kept in
  your operating system's credential store, so other programs running as you could reuse that session until it expires.
- **Warehouse:** queries need one. Pass `--warehouse`, or set a default warehouse on your user.
- **Other names refused:** it answers only requests addressed to `127.0.0.1` or `localhost`.

## Developing Explorer

```bash
# API on :8080, using a snow CLI connection (key pair or similar, so no browser)
cd backend && uv venv --python 3.13 .venv && uv pip install --python .venv/bin/python -r requirements.txt pytest httpx pyyaml
SNOWFLAKE_CONNECTION_NAME=snowstate_dev .venv/bin/python -m uvicorn main:app --reload --port 8080

# UI with hot reload on :5173; it proxies /api to :8080
cd frontend && npm ci && npm run dev
```

## Demo data

```bash
make -C .. build   # the generator uses the repo's bin/snowstate (or SNOWSTATE_BIN)
export SNOWSTATE_SNOWFLAKE__ACCOUNT=... SNOWSTATE_SNOWFLAKE__USER=... \
       SNOWSTATE_SNOWFLAKE__PRIVATE_KEY_PATH=...
demo-data/generate.sh
```

The target database and schema come from `demo-data/snowstate.yaml`. The script
refuses any database whose name lacks a `DEMO` or `DEV` word, because its last
step writes snowstate's tables directly.

The script runs snowstate's migrations, then 69 real `terraform apply` runs
through `snowstate exec` against free `terraform_data` stand-in resources:
networks, RBAC, a warehouse and an ingest service across dev, staging and
prod. Each run carries faked GitHub Actions provenance. The story also
includes a restore and an apply killed mid-run, which leaves its lock held.

The runs all happen within minutes, so the script finishes with
`.work/backdate.sql`. That script spreads the timestamps (and fills in
plausible authors) over about 90 days, and it only ever touches
the configured demo or dev schema. Re-running the script replays the story on top of the existing
history.

## Tests

```bash
cd backend && .venv/bin/python -m pytest -q   # integration tests hit real Snowflake (DEMO and SAMPLE backends)
cd frontend && npm test                       # unit tests for tree, timeline and graph logic
node frontend/scripts/shots.mjs               # screenshots of a running app into /tmp/snowstate-shots
```

## Deploy

1. Run `sql/00_accountadmin_setup.sql` once, as ACCOUNTADMIN.
2. Deploy with `snow app deploy --connection <a connection using role SNOWSTATE_APP_DEV>`.
   The first serverless deploy can wait up to a few hours for the account's
   app URL certificate.
3. Share it with `GRANT USAGE ON APPLICATION SERVICE TF_STATE_DEV.APPS.SNOWSTATE_UI TO ROLE <role>;`
