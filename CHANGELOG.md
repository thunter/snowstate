# Changelog

## Unreleased

- Explorer's `app.yml` uses argument-list commands, which current Snowflake CLIs require, and starts through `serve.py`.
- Run Explorer on your own computer with `uv run local.py --account … --user …`: browser sign-in on Snowflake's own login page (or `--sso`), your own role, and
  `127.0.0.1` only.
- Migration 0003 adds `STATE_SUMMARY`, `LOCK_SUMMARY` and `AUDIT_EVENTS`, so a reader sees states, locks and the audit
  log without any table. Locks are named by a hash of their ID. Explorer now reads views only.
- Explorer, the read-only web UI, now lives in `explorer/`, with its own CI checks that run when it changes. Its demo
  generator refuses any database not marked demo or dev.
- `gc` reads stage object ages on the 1st to the 9th of the month too. Before, those days' dates didn't parse,
  so every body counted as of unknown age and none were collected.
- Development builds report the version from the last release tag (`v0.1.0-4-g…`), not the `v0` major tag.
- gosnowflake 2.4.1. State bodies are uploaded to the stage with `UploadStream` instead of the deprecated
  `WithFilePutStream`, still stored exactly as gzipped.
- In `schema_per_project` tenancy, every Inventory and graph view is combined across projects in `CONTROL`, and links
  between states in different projects resolve there. `migrate` now rebuilds the combined views too.
- The operator guide describes the Inventory: what is and isn't captured, its settings, `inventory rebuild` and the
  views, with the grants that let the reader role reach `CONTROL`.
- `snowstate inventory rebuild [--prefix p] [--all-versions]` builds Inventory for versions written before it existed,
  or after a rules change, and skips versions already built with the current rules. Run it as the admin role.
- `state restore` copies the restored version's Inventory as stored, without parsing the state again, and records
  Provenance `restore`. `VERSION_PROVENANCE` now shows `RESTORED_FROM`.
- `snowstate exec` records each version's Provenance: the repository, commit, branch, uncommitted changes, module path
  and, in GitHub Actions, the run link. `VERSION_PROVENANCE` shows it. A credential in the remote URL is never kept.
- Inventory records outputs, with their type and sensitive flag but never a value, and which states read which through
  `terraform_remote_state`. `CURRENT_OUTPUTS` and `CURRENT_STATE_LINKS` list them, and the graph views show them as
  output nodes and `reads state` edges.
- Inventory keeps allowlisted identifying attributes, such as `name` and `arn`, on Instances and graph nodes, as
  `IDENTIFYING_ATTRIBUTES`, and never anything the state marks sensitive. `inventory.enabled` and `inventory.identity_attributes` configure it.
- Inventory now records Dependencies and modules. `GRAPH_NODES` and `GRAPH_EDGES` describe each state as a graph, at
  Resource or Instance level, with history views for any past version, so a visualisation never needs a state body.
- Every state write now stores its Inventory: each Instance's type, name, mode, module, provider, index key and status,
  with no attribute values. `CURRENT_INSTANCES` lists them, and `STATE_RESOURCES` now includes large, stage-stored
  states. A state that can't be read, such as an encrypted one, is still saved, with its Inventory marked skipped.
- **Fixed a critical mascot regression.** The README's closing emoji read "fox snow", misidentifying Statey as a
  foxsnow, a species not known to exist. They now read ❄️🦊, "snow fox", in the correct order. No state was harmed.
- Add the Foundation, a Terraform module for an Install's account-level objects, and the Seed that starts it.
- Add runbook procedures for recovering and removing an Install.
- Add `snowstate seed`, which prints the Seed SQL with a public key filled in.
- Add `snowstate install`, which creates an Install with the real Terraform or OpenTofu and moves its state into snowstate.
- `snowstate doctor` warns when secondary roles mean it can't prove the configured role's grants.
- **Breaking:** `snowflake.role` and `snowflake.warehouse` now default to `TF_STATE_SVC` and `TF_STATE_WH`, the names a
  default Install creates. Set them explicitly to keep the old `SNOWSTATE_SVC` and `SNOWSTATE_WH`.
- Remove `deploy/snowflake/bootstrap.sql`. The Seed and `snowstate install` replace it, and the `schema_per_project` and
  GitHub identity setup is in the operator guide, marked unverified.
- `snowstate migrate` says which role to use when it lacks privileges.
- `snowstate install --write-only` writes the Foundation's Terraform code without running anything.
- `snowstate install` is safe to run again: it resumes where it stopped, applies later Foundation changes through snowstate, and shows any difference from the shipped code.

## 0.1.0 - 2026-11-01

- HTTP state backend protocol over a frontend-neutral core, with an in-memory store for tests.
- Token, loopback-secret and mTLS authentication, with scope-based authorization.
- `snowstate exec` sidecar mode.
- Snowflake store: hybrid locking, versioned writes, inline and stage blobs, audit, inventory view.
- `migrate`, `doctor`, token, state, lock, project and gc commands, and the admin HTTP API.
- Dockerfile, Kubernetes example, multi-arch release build, and operator documentation.
- GitHub Actions: workload identity federation, CI context in audit rows, step summaries, `action/setup`.
- Release tags are validated as semver, prereleases are marked, and the image is multi-arch.
- CI skips long jobs for documentation-only changes.
- `action/setup` works with major tags such as `@v0`.
- Stable releases need a matching `CHANGELOG.md` section.
- Structured logs, Prometheus metrics, health and readiness endpoints.
