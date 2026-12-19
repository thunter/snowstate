# AGENTS.md

Explorer: the read-only web UI over **snowstate**, a Terraform/OpenTofu state
backend that stores state in Snowflake. Explorer lives in `explorer/` inside the
snowstate repo. The repo root's `SPEC.md` (§14.4 is Explorer's milestone, M10),
`GLOSSARY.md`, ADR 0001 and `pkg/snowstate/store/snowflake/migrations/*.sql`
are the authority on the design and the data model, and the root `CLAUDE.md`
rules apply here too. Run, test and deploy commands are in `README.md`.

## Status (as of 2026-12-19)

- Moved into the snowstate repo (#33). M10's tickets are sub-issues of #31.
- **Not deployed.** The user paused the SAR deploy over the serverless 1-hour
  idle billing minimum, because this is a personal account. For now they prefer
  to run the app locally.
- The one-off ACCOUNTADMIN script `sql/00_accountadmin_setup.sql` **has been
  run** on the dev account. M10 replaces it and deletes it (#40).
- Lint with `uvx ruff@0.17.8 check backend demo-data local.py serve.py` (rules in `ruff.toml`).
  The demo generator refuses any database not marked demo or dev.
- Run locally with `uv run local.py --account ... --user ...` (browser sign-in via Snowflake's local-application OAuth or `--sso`, your own role, 127.0.0.1 only).

## Decisions and why

These came out of a design interview with the user. Keep to them unless the
user reopens one.

- **SAR, not a Native App.** The app is for the user's own account for now. A
  Native App may come later, so the app reaches data only through
  `backend/db.py` and `backend/queries.py`.
- **Custom React UI, not Streamlit.** The user found Streamlit too limiting.
  - Graphs: Cytoscape.js with ELK, using compound nodes for state > module >
    resource > instance.
  - Timeline: bespoke D3 swimlanes.
- **The Python FastAPI backend was the user's explicit choice.** On SAR, Python
  can only run on `SERVERLESS` compute.
- **Read-only, owner's rights.** No unlock, restore or token actions; those
  stay in the snowstate CLI. Caller's rights is possible later
  (`snowflake_access.caller_connection` exists but isn't wired in).
- **The app reads only the contract: reader views, never a table.** That is
  `VERSION_PROVENANCE`, `GRAPH_NODES_HISTORY`, `GRAPH_EDGES_HISTORY`,
  `GRAPH_NODES`, `GRAPH_EDGES` (current versions: the estate Resources view),
  `GRAPH_STATES`, `CURRENT_INSTANCES`, `CURRENT_STATE_LINKS`, and from
  migration 0003 `STATE_SUMMARY`, `LOCK_SUMMARY` and `AUDIT_EVENTS`.
  `tests/test_views_only.py` enforces it. A lock is named by `LOCK_REF`, a hash
  of its ID; the ID itself never reaches the app.
- **"Changed" means structural change.** An object was added or removed, or its
  identifying attributes or parent changed. The UI labels it that way, never as
  a plan diff.
- **Backends are discovered, not configured.** The app looks for schemas
  with the `STATE_RESOURCES` view. Without the `AUDIT_EVENTS` view a backend
  counts as "not ready" (migration 0003 missing) and gets a 409. A backend id
  only reaches SQL after matching the discovered list, quoted. Keep that
  allow-list: it is the injection guard.
- **Home screen:** a workspace tree (project > prefix > workspace) leading to
  swimlane timelines. A prefix shows all of its workspaces. Polling runs every
  30s, only while the tab is visible.

## snowstate gotchas

- **Serials repeat after a restore.** A restore copies the old state byte for
  byte, serial included. Order versions by `(CREATED_AT, VERSION_ID)`.
  `VERSION_ID` is a UUIDv7, so it is time-ordered. Key any per-version logic on
  `VERSION_ID`, never on `(state_key, serial)`. A regression test covers this.
- **Inventory attributes:**
  - `IDENTIFYING_ATTRIBUTES` is an allowlist (`name`, `fully_qualified_name`,
    `arn`, `self_link`; `id` is excluded on purpose).
  - The demo config adds `input`, because the `terraform_data` stand-ins carry
    their names there.
  - A resource-level node only has attributes when it has exactly one
    instance, so `diff.py` marks a resource changed when any of its instances
    changed.
- **Remote-state links:**
  - `STATE_LINKS.TARGET_KEY` is set only when the backend is `"http"`, the
    `config` isn't sensitive, and the address contains `/v1/states/<key>`.
  - In the demo, `ss_password` is deliberately not marked `sensitive` for this
    reason. It is a per-run loopback secret.
- **snowstate's own connection settings:** snowstate reads config from
  `--config`/`snowstate.yaml` or `SNOWSTATE_SNOWFLAKE__*` env vars, using
  key-pair auth. It does **not** read `connections.toml`.
- **Provenance:** only GitHub Actions is detected (`GITHUB_ACTIONS=true` plus
  the `GITHUB_*` variables). Setting these locally fakes CI provenance, which
  is how the demo does it.

## Snowflake environment

- **Connection:** `snowstate_dev` (role `SNOWSTATE_DEV`, warehouse
  `SNOWSTATE_DEV_WH`, key-pair `~/.snowflake/keys/snowstate_dev.p8`).
- **Backends:**

  | Backend | State |
  |---|---|
  | `TF_STATE_DEV.DEMO_BACKEND` | Generated demo: 8 states, 67 versions, one restore, one held lock |
  | `TF_STATE_DEV.SAMPLE_BACKEND` | 1 real state |
  | `TF_STATE.BACKEND`, `TF_STATE_PLAY.BACKEND` | Still on migration 0001, so "not ready" |

- **App owner role:** `SNOWSTATE_APP_DEV`. To act as it, prefix commands with
  `SNOWFLAKE_CONNECTIONS_SNOWSTATE_DEV_ROLE=SNOWSTATE_APP_DEV`; the `--role`
  flag did not take effect.
- **Cost is a live constraint.** This is a personal account. Resource monitor
  `AGENT_TEST_MONITOR` stopped `SNOWSTATE_DEV_WH` part-way through the session,
  at about 1 credit. Before anything heavy (demo regeneration is about 70
  snowstate sessions, about 0.8 credits), say so and get a yes. Stop local
  servers when you're done.

## Demo data

`demo-data/story.py`, run through `generate.sh`, drives real
`terraform apply` runs via `snowstate exec` against the stacks in
`demo-data/stacks/*`. The stacks use `terraform_data`, so nothing real is
created.

- **Remote-state reads:** the stacks read each other through the sidecar. A
  shell wrapper turns `TF_HTTP_ADDRESS` and `TF_HTTP_PASSWORD` into
  `TF_VAR_ss_base` and `TF_VAR_ss_password`.
- **Backdating:** all the applies happen within minutes, so the script ends by
  writing and running `.work/backdate.sql`. It spreads that run's new versions
  and their audit events over about 90 days and assigns plausible authors.
  This is the only direct write to snowstate tables, and it must only ever
  target `DEMO_BACKEND`.
- **The held lock is intentional.** The last step kills an apply to leave a
  lock on `apps/ingest/prod`. The next run releases it before starting.
- **Re-running the script** replays the story on top of the existing history.
  For a clean slate, run `CREATE OR REPLACE SCHEMA TF_STATE_DEV.DEMO_BACKEND`
  first. Never run that reset in parallel with the generator.
- **Story edits:** keep steps that actually change something. An apply with
  no changes writes no version.

## Working on the code

- **Integration tests hit real Snowflake** (`DEMO_BACKEND` and
  `SAMPLE_BACKEND`), with no mocks, matching snowstate's own preference. Run
  `backend/.venv` with Python 3.13 to match the SAR runtime.
- **Check UI changes visually.** Run the app on :8080, then
  `node frontend/scripts/shots.mjs` and read the PNGs in
  `/tmp/snowstate-shots`. Pass `SHOT_HASH` to pick the backend and selection.
  Screenshots caught real bugs that the build and tests missed.
- **Relative URLs:** keep Vite `base: "./"` and the relative `./api/...`
  fetches. SAR may serve the app under a URL prefix.
- **Known follow-up:** the bundle is about 700 kB gzipped, mostly ELK.
  Lazy-loading ELK is the obvious fix.

## Deploy (when the user asks)

`app.yml` is a SAR v2 manifest:
- name `SNOWSTATE_UI`, in `TF_STATE_DEV.APPS`
- `runtime: python`, `compute_resource: SERVERLESS`
- build EAI `SNOWSTATE_UI_BUILD_EAI`, which allows PyPI and npm

Load the `snowflake-apps` skill, then summarise the settings and get explicit
approval before `snow app deploy`, run as `SNOWSTATE_APP_DEV`.

Before approval, remind the user of three things:
- The owner role and the compute resource are fixed once the service is
  created.
- The first deploy can wait up to 3 hours for the account's app URL
  certificate.
- Serverless bills at least 1 hour of idle time. The way to avoid that is
  `ALTER APPLICATION SERVICE TF_STATE_DEV.APPS.SNOWSTATE_UI SUSPEND` after use.
