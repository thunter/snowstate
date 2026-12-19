# Decisions and verification log

Every VERIFY outcome and every deviation from `SPEC.md` is recorded here.

Sources read for the protocol section: `hashicorp/terraform` tags `v1.17.1` (ff6329e) and `v1.5.7`,
`opentofu/opentofu` `main` (6356fbe, 2026-10-30, `tofu` 1.13.2 is the installed binary), and
`hashicorp/go-retryablehttp` `v0.7.8` (the version both pin). Paths below are relative to
`internal/backend/remote-state/http/` unless stated. `TF` = Terraform 1.17.1, `OTF` = OpenTofu main.

## Answers to SPEC §15

| # | Answer | Source |
|---|---|---|
| A1 | AWS: `AWS_AP_SOUTHEAST_6`, Snowflake 10.39.101. Hybrid tables expected GA. | `SELECT CURRENT_REGION()`, spec owner edit |
| A7 | Postgres backend ruled out. | spec owner edit |
| A10 | The account has no account-level network policy. | `SHOW PARAMETERS LIKE 'NETWORK_POLICY' IN ACCOUNT` |
| Others | Defaults from §15. | |

BCR bundle `2025_03` status is `RELEASED`, so the 64 MB BINARY / 128 MB VARCHAR limits apply.

## Protocol (§4.0)

| Question | Finding | Reference |
|---|---|---|
| Status codes treated as "no state" on GET | `204` and `404`, plus a `200` with an empty body. We send `204`. Both clients treat `401`, `403`, `500` as errors with specific messages; anything else is "Unexpected HTTP response code". | TF `client.go:154-169`, `:183`; OTF `client.go:192-207` |
| `Content-MD5` on POST | Sent on every request that has a body, as base64 of the MD5. | TF `client.go:61-69`; OTF `client.go:71-77` |
| `Content-MD5` on GET response | Read when present. If absent the client computes its own. A malformed value is an error. | TF `client.go:188-200`; OTF `client.go:227-238` |
| Lock body | `statemgr.LockInfo` JSON with exactly `ID, Operation, Info, Who, Version, Created, Path`. The ID is client-generated. | TF `client.go:86-87`, `internal/states/statemgr/locker.go:118-141`, `:180-186` |
| Lock success and conflict | `200` is success. `409` or `423` is a conflict, and the body must be `LockInfo` JSON or the error message loses the holder. `401`/`403` have their own messages. | TF `client.go:93-123` |
| Normal unlock body | The same `LockInfo` JSON sent at lock time. Only `200` is success. | TF `client.go:131-142`; OTF `client.go:148-180` |
| **Terraform `force-unlock` body** | **Empty body**, confirmed. A fresh process has nil `jsonLockInfo`, so the request has no body. `Content-MD5` of the empty string is still sent because the pointer is non-nil. The ID typed by the user is **not sent**; Terraform 1.5.7 behaves the same. | TF `client.go:61`, `:131`; TF 1.5.7 `client.go:133`; `internal/command/unlock.go:107` |
| **OpenTofu `force-unlock` body** | **Not empty, which differs from the spec's belief.** OTF builds a zero `LockInfo`, sets only `ID` to the user-supplied value and sends it: `{"ID":"<id>","Operation":"","Info":"","Who":"","Version":"","Created":"0001-01-01T00:00:00Z","Path":""}`. | OTF `client.go:148-166`, `internal/command/unlock.go:135` |
| Write URL | `?ID=<lockID>` is added only if this process took the lock. | TF `client.go:209-215` |
| Write success | `200`, `201` or `204`. Anything else is "HTTP error: N" and the body is ignored. | TF `client.go:237-242` |
| Delete | No body and no `?ID=`. Only `200` is success. The client never sends `?ID=` on delete. | TF `client.go:249-261` |
| Workspaces | Not supported by the http backend in either client. Only `default` works. | TF `backend.go:309-331` |
| Retry | `go-retryablehttp`: retries connection errors, `429`, and `5xx` other than `501`. It does not retry `4xx`. `Retry-After` is honoured on `429` and `503`. Defaults: `retry_max=2`, `retry_wait_min=1`, `retry_wait_max=30`. | go-retryablehttp `client.go:495-542`, `:553`; TF `backend.go:187-219` |
| Env vars for connection config | `TF_HTTP_ADDRESS`, `TF_HTTP_LOCK_ADDRESS`, `TF_HTTP_UNLOCK_ADDRESS`, `TF_HTTP_USERNAME`, `TF_HTTP_PASSWORD` and the method/retry variants are read at Configure time. | TF `backend.go:121-246` |
| New config args | OTF adds `headers` (a map; `Authorization` conflicts with `username`). TF has none beyond §4.1. `headers` would make the SPCS non-goal in §1.2 reachable for OpenTofu only. | OTF `backend.go:124-148`, `:254-273` |
| `terraform plan` writes state? | No write path in `opPlan`. It only reads and locks. `plan -refresh-only` is also a plan; only `terraform refresh` persists. Runtime proof is e2e scenario 9. | TF `internal/backend/local/backend_plan.go`, `backend_refresh.go:110` |

### Deviations that follow from the protocol findings

**D1. OpenTofu force-unlock is recognised by shape.** §4.3 treats only an empty body as force-unlock. With that rule,
`tofu force-unlock <id>` would look like a normal unlock and never write the `FORCE_UNLOCK` audit row that scenario 3
requires, and it would bypass `locking.allow_force_unlock`. So an UNLOCK whose body has an `ID` but empty `Who` and
`Operation` is treated as a **force unlock conditional on the ID**. A matching ID releases the lock and audits
`FORCE_UNLOCK`. A wrong ID returns `409` and changes nothing, which is safer than Terraform's unconditional path.
Normal unlocks from both clients always carry `Who` and `Operation`.

**D2. A DELETE with a lock held always returns 423.** The client never sends `?ID=` on delete, so a holder cannot prove
ownership unless it adds the parameter by hand. This is the §4.3 rule applied literally. It is called out because
`terraform workspace delete` does not apply to http.

## Scaffold decisions

- Module path is `github.com/thunter/snowstate`, from the `origin` remote.
- gosnowflake started on v1.19.1, the newest v1.x, as §2 requires. See D36 for the later move to v2.
- `koanf` loads flag values with `k.Set` rather than through the `posflag` provider. That lets each command expose only
  the flags it needs, and the precedence stays flags > env > file.
- Only `SNOWSTATE_*` variables containing `__` are config keys, so `SNOWSTATE_KEY`, `SNOWSTATE_TOKEN_PEPPER` and
  `SNOWSTATE_IT_*` cannot leak into the config tree.

## M1 decisions

**D3. OpenTofu encrypted states do not need `version`.** §4.3 rejects a body without `version`, but §10.8 requires
encrypted states to work, and OpenTofu's encrypted payload is
`{"serial":N,"lineage":"…","meta":…,"encrypted_data":…,"encryption_version":"v0"}`
(`internal/encryption/base.go:107`, `state.go:68-69`). A body with `encryption_version` is exempt from the `version`
check. `serial` and `lineage` are still required.

**D4. `Lock` audit rows share the lock's transaction.** §6.5 shows acquire as an autocommit `INSERT`, while §6.1 says
LOCK audit rows are written in the same transaction as the change. §6.1 is the stronger guarantee, so acquire runs as
`BEGIN; INSERT LOCKS; INSERT AUDIT_LOG; COMMIT`.

**D5. `store.Tx` keeps the rules in `service`.** The service runs the §6.4 steps as a closure inside `Store.InTx`, so
both stores get identical logic and neither contains rules.

**D6. `*` in a scope pattern crosses `/`.** `platform/*` has to cover `platform/network/prod`, as §5.1's examples
intend, so `path.Match` semantics would not work. `?` does not match `/`.

**D7. mTLS principals get their scopes from `TOKENS`.** §5.1 maps a CN to a principal but does not say where its scopes
come from. They are the union of that principal's live tokens, so deny-by-default still holds.

**D8. `ListStates`-style endpoints authorize with an empty key.** The authorizer treats `""` as "has this permission on
any key", and results are then filtered per key.

**D9. Test store persistence.** `--store=memory` also honours `SNOWSTATE_TEST_STORE_FILE`, which snapshots the store to
JSON after each change. Separate `exec` processes need this to share state in scenarios 9 and 10, and it is how e2e
tests read the audit log. It sits behind the same `SNOWSTATE_ALLOW_TEST_STORE=1` gate.

**D10. Additional typed errors.** `ErrInvalidLock`, `ErrSerialRegression` and `ErrCommitUnknown` extend the list in §3.

E2E findings: `terraform state pull` prints through a helper that appends one newline, so byte comparison must allow
for it. `state push` makes the client bump `serial` again when it persists.

## M2 decisions

**D11. The sidecar's child runs in its own process group.** §8.1 says to forward SIGINT and SIGTERM, but a terminal
Ctrl-C signals the whole foreground group, so forwarding alone delivers it twice, and Terraform treats a second SIGINT as
"abort immediately". With `Setpgid` the child only sees the forwarded signal. On a terminal the child's group is also
made the foreground group (`Foreground`/`Ctty`), otherwise its prompts stop with SIGTTIN. Verified on a real pty:
`read` works and Ctrl-C arrives once. `TestSidecarSignalReachesChildOnce` covers the non-tty case by signalling the group.

**D12. Sidecar logging defaults to warnings on stderr.** Terraform owns the terminal, so `log.level=info` (the default)
is lowered to `warn` for `exec`, in text format. Any other configured level is honoured.

**D13. Audit principal in sidecar mode is `snowflake.user`.** The Basic username is the fixed value `sidecar` from §8.1,
which would make audit rows useless, so `LoopbackSecret.Identity` replaces it with the Snowflake user and `Source` is
`snowflake`.

**D14. After `--shutdown-grace` following a second signal, the child is killed.** §8.1 says the server stops then, and
leaving a child running against a dead backend would only produce confusing errors. The lock stays held and the release
command is printed.

## Snowflake verification (M3)

Verified on a real account in region `AWS_AP_SOUTHEAST_6`, Snowflake 10.39.101. First run on gosnowflake v1.19.1, and re-run in full on v2.3.0 (D36).

| VERIFY | Outcome |
|---|---|
| Hybrid PK violation code (§6.5) | Number **200001**, SQLSTATE 22000. Matched on the number. |
| Single transaction across hybrid and standard tables | Works: `INSERT` into both then `COMMIT`. `FOR UPDATE` on a hybrid row also works inside it. |
| `DECOMPRESS_STRING(..., 'GZIP')` (§6.2) | **Does not work.** Error 100194 `Unknown compression method 'gzip'`. See D15. |
| Maximum BINARY bind (§6.3) | An 8.2 MB (7.8 MiB) payload binds and round-trips, so the 8 MiB default stands. `TestInlineMaxBinds` keeps this honest. |
| Key length on a hybrid PK | 512 characters works. |
| BCR 2025_03 | `RELEASED`; `BINARY(67108864)` is accepted. |
| Concurrency test, hybrid (§12.3) | **Passed**: exactly one winner in each of 10 rounds of 25 goroutines. |
| Standard-table `MERGE` with binds | Needs explicit casts (`?::VARCHAR`), used throughout. |
| WIF field names (§5.2) | `Authenticator = AuthTypeWorkloadIdentityFederation`, `WorkloadIdentityProvider`, `Token`. Exercised in M6.5. |
| Stream PUT/GET | `WithFileStream` for PUT; `WithFileTransferOptions{GetFileToStream:true}` + `WithFileGetStream` for GET. The object name comes from the base name of the file URL. With driver v2, GET uses `SnowflakeConnection.DownloadStream`, and a missing object is error 264006 (see D36). |

Error numbers acted on (`store/snowflake/errors.go`): 200001 (duplicate key), 200010 and 200012 (hybrid row contention),
264006 (no file to GET), 2003 and 3001 (access), 390114 (session expired), 606 (warehouse), 625/628/630 (timeouts).

**D15. Inline blobs are zlib, not gzip.** §6.2 said to switch encoding if gzip did not work. Snowflake's `COMPRESS` supports
`SNAPPY`, `ZLIB`, `ZSTD` and `BZ2`. Go's `compress/zlib` output (RFC 1950) decompresses unchanged, with no framing
prefix. Inline bytes are now zlib, and the column is `CONTENT_ZLIB` rather than `CONTENT_GZIP`, since nothing had been
deployed. Stage blobs stay gzip with `.json.gz`, as §6.3 specifies.

**D16. The inventory view is guarded.** There is no `TRY_DECOMPRESS_STRING`, and one bad row would fail the view for
every state. The view uses `IFF(SIZE_BYTES <= 134217728, DECOMPRESS_STRING(...), NULL)` and `TRY_PARSE_JSON`. A state
beyond VARCHAR's 128 MiB maximum is absent from the view rather than breaking it. A 120 MiB state was tested and is listed.

**D17. Row contention is retried for up to 30 s.** Inside a transaction, a statement that would wait on a hybrid row lock
is aborted (200010), and a row's wait queue is capped at about 20 (200012). `InTx` rolls back and retries with jitter for
up to `LOCK_TIMEOUT`'s default of 30 s, then returns `ErrUnavailable`, which clients see as `503` and retry. This is safe
because a retried transaction only ever loses to the primary key.

**D18. `Lock` reads first, and the lock row is the last statement.** §6.5 inserts and reads on violation. Doing that in a
transaction caused a priority inversion on the real account: blocked `INSERT`s occupy warehouse concurrency slots, the
winner's next statement queues behind them, and everyone stalls until `LOCK_TIMEOUT`. The order is now plain read, audit
insert, lock insert, `COMMIT`, so the winner holds the row only through `COMMIT`, and a loser's rollback removes its audit
row. A visibly held lock is reported with no write. The primary key still decides a true race. This costs one extra
`SELECT` per LOCK and took the 25-goroutine, 10-round test from 307 s to 38 s with no stalls.

**D19. The write fence uses `SELECT ... FOR UPDATE`.** §6.4 uses a plain read. Under READ COMMITTED a force-unlock plus a
new acquire could otherwise land between a holder's fence check and its commit. The row lock makes them wait. Conflict
reporting uses `Tx.PeekLock`, which takes no row lock, otherwise losers queue up just to report a conflict.

**D20. `net/http` in `sfconn`.** §3's rule says nothing under `pkg/` imports `net/http`, and that `TestImportBoundaries`
runs `go list -deps ./pkg/...`. gosnowflake itself depends on `net/http`, so that literal check cannot pass. The test
instead enforces three things: nothing in `pkg/` imports `internal/` or Terraform libraries, no package except `sfconn`
imports `net/http` directly (§5.2 needs it to fetch GitHub OIDC tokens), and the core (`service`, `keys`, `store/memory`)
is free of `net/http` and gosnowflake transitively.

**D21. `SCHEMA_MIGRATIONS` has a `SCOPE` column.** `schema_per_project` tracks versions per schema in one control table,
so the key is `(SCOPE, VERSION)`, not `VERSION` as in §6.1. `AUDIT_LOG` also exists in the control schema for rows with no
state key (token admin, GC). `PROJECTS` always exists, though it is only used in `schema_per_project`.

**D22. New dependency: `github.com/youmark/pkcs8`.** The stdlib cannot read encrypted PKCS#8 keys, which `private_key_passphrase`
needs.

**D23. `doctor` checks that `LOCKS` is hybrid, rather than creating a hybrid table.** The runtime role has no DDL, by design
(§10.5). `HybridSupported`, which does create one, is for `migrate`.

**D24. Driver logging is off.** `sfconn` sets gosnowflake's log level to `fatal` so that SQL text cannot reach logs.

**Integration environment note.** `SNOWSTATE_IT_ACCOUNT` in `~/.config/snowstate/it.env` still held the `dev_setup.md`
placeholder `orgname-accountname` during this build. Every other value matched the `snowstate_dev` connection, so test
runs set the account from that connection for the process only. `it.env` was not changed.

## M4 decisions

**D25. `lock release` asks first.** §8 gives `snowstate lock release <key> [--force]` without saying what `--force`
changes. Without it the holder is shown and the command asks for confirmation, and with no answer (a script, closed stdin)
it refuses. `--force` skips the question. Both audit `FORCE_UNLOCK`.

**D26. Operators can always release locks.** `locking.allow_force_unlock=false` restricts the state API only.
`DELETE /v1/admin/locks/...` (which needs `admin`) and the CLI still work, otherwise a stuck lock could not be cleared.

**D27. Restore bypasses the serial guard.** A restore goes backwards on purpose, and its bytes cannot change, so
`state.reject_serial_regression` does not apply to it. The new version has the old serial and sets `RESTORED_FROM`.

**D28. Restoring content that is already current is a no-op**, matching idempotent PUT, and returns the current version.

**D29. GC rules.** A version goes only when it fails both `keep_versions` and `keep_days`. The current version always
stays. `keep_versions: 0` means unlimited. A locked state is never purged. GC removes the pointer, then rows, then blobs,
so a crash can leave orphans but never a row pointing at a missing blob.

**D30. Orphan blobs must be an hour old.** Blobs upload before the metadata transaction, so a recent unreferenced blob may
be a write in flight. A blob with an unreadable timestamp is treated as recent, so it is kept. A test confirms real `LIST`
timestamps parse.

**D31. Project name collisions are refused.** `P_<PROJECT>` maps `my-app` and `my_app` to one schema, which would silently
merge tenants. `project create` refuses the second, because the schema is an isolation boundary.

**D32. `Principal.Scopes` extends §3's `Principal`** so the scope authorizer stays stateless.

**D33. Project roles' grants.** §5.3's lists are applied by `--permissions`: `read` gives `SELECT` on the tables and `READ`
on the stage, `lock` gives `SELECT, INSERT, DELETE` on `LOCKS`, `write` gives the `STATES`, `STATE_VERSIONS` and stage
privileges. Every role gets `INSERT` on `AUDIT_LOG`, and `USAGE` plus read access to the control tables that listing and
`migrate` checks need.

### Open: role isolation is not verified on a real account

`TestSchemaPerProjectIsolation` (§12.3) is written but **has not run**. It needs two roles the test user can assume, each
with `USAGE` on the warehouse. During this build the environment's permission policy refused an attempt to create a test
role and grant it, and `SNOWSTATE_DEV` also holds warehouse `USAGE` without `GRANT OPTION`. So `TestSchemaPerProjectRouting`
(no grants) is what ran. Whether `FOR UPDATE` on `LOCKS` needs more than `SELECT, INSERT, DELETE` is therefore also
unconfirmed. To run it, an admin creates the roles per `dev_setup.md` §3.2 and sets `SNOWSTATE_IT_ROLE_A` and
`SNOWSTATE_IT_ROLE_B`.

## M5: standard-mode locking

**Concurrency result (§6.5, §12.3).** `TestStandardModeConcurrency` ran 25 goroutines for 10 rounds on a reused row and
10 rounds on a fresh key, on the same account as above. **Every one of the 20 rounds had exactly one winner.** Two winners
never occurred, so standard mode is not marked unsafe and remains available behind `locking.standard_mode_acknowledged`.

This is one measurement, not a proof, and the mode stays EXPERIMENTAL for these reasons:

- **The primary key is not enforced.** Safety comes only from table-level DML locks serialising the transaction. Whether
  a blocked `UPDATE` re-evaluates its predicate is not documented behaviour, and this test only observes that it held.
- **The lock is on the whole `LOCKS` table.** Rounds took about 18 s against about 3.8 s for hybrid, and four racers per
  round hit `LOCK_TIMEOUT` (error 625), returning `503`. That is safe, but unrelated states contend with each other.
- **The write fence is weaker.** `FOR UPDATE` is hybrid-only, so D19's protection does not apply.

Hybrid remains the only mode recommended for production.

**D34. Standard mode clears lock rows rather than deleting them**, so later acquires skip the seed `MERGE`, the riskiest
step on a table with no enforced key. `getLock` and `ListLocks` filter on `LOCK_ID IS NOT NULL`.

**D35. `migrate` always probes hybrid support.** In hybrid mode, if the probe fails it stops with guidance rather than
failing later on `CREATE HYBRID TABLE`. In standard mode it reports when hybrid would be available. A dry run skips the
probe because it creates and drops a table.

## M6 decisions

**D36. gosnowflake v2.3.0 instead of v1.x (deviates from §2).** `govulncheck` reported GO-2026-6665 (CVE-2026-86597, the
driver writes sensitive information to logs) as reachable. It covers the whole v1 module path, and the fix shipped in
v2.2.0. §2 asks for the latest v1.x, but §10.7 requires `govulncheck` to pass and the project forbids logging secrets, so
security wins. The full integration suite was re-run on v2. API changes: `WithFilePutStream` replaces `WithFileStream`,
and blob reads use `SnowflakeConnection.DownloadStream`, which streams rather than buffering.

Driver v2.3 also turned OCSP checks off by default. `sfconn` sets `OCSPFailOpen: OCSPFailOpenTrue`, keeping v1's posture
(check revocation, fail open if the responder is unreachable).

Transitive upgrades for reachable or imported advisories: `aws-sdk-go-v2/service/s3` and `eventstream` (GO-2026-5764),
`golang.org/x/net` (GO-2026-66xx, 68xx), `go.opentelemetry.io/otel` (GO-2026-5506).

`govulncheck` still lists GO-2026-5932 (`golang.org/x/crypto/openpgp` is unmaintained) in a required module. There is no
fix, and neither this code nor its imports call it, so the scan passes.

**D37. Release builds are a Makefile target, not goreleaser.** `make release` cross-compiles the six platforms and writes
`checksums.txt`, which avoids a tool §2 does not list.

**D38. Docker was not available on the build machine**, so the image has not been built or run locally. CI builds it.

**D39. Runbook order for recovering `errored.tfstate`.** §8.4 says to `state push` and then release the lock. That cannot
work: `state push` must take the lock, and the crashed run still holds it. The runbook releases first, then pushes.

**D40. `migrate` and `project` connect without a session schema.** Following the README literally found that Snowflake
rejects a login naming a schema that does not exist (390201), so a first `migrate` could never run. The store qualifies
every name, so provisioning commands simply leave the session schema unset. `TestCLIMigrateCreatesTheSchema` covers it.

## M6.5: GitHub Actions

| VERIFY | Outcome |
|---|---|
| WIF fields (§5.2) | `Authenticator = AuthTypeWorkloadIdentityFederation`, `WorkloadIdentityProvider = "OIDC"`, and the JWT in `Token` (`auth_wif.go:86`, read through `sfconfig.GetToken`). **Not exercised against Snowflake**: see below. |
| OIDC token response (§5.2) | JSON field `value`, from `@actions/core` `oidc-utils.ts`. |
| `sub` claim formats (§8.4.1) | Recorded in `docs/github-actions.md`, from GitHub's OIDC reference. An environment takes precedence, and a colon becomes `%3A`. |
| Plan writes state? (§8.4.1) | **No**, for `plan`, `plan -refresh-only` and `plan -out`, on all three clients. Scenario 9 asserts no `PUT`. |
| Cancellation timings (§8.4.4) | SIGINT, then SIGTERM after 7.5 s, then process-tree kill after 2.5 s (`Runner.Sdk/ProcessInvoker.cs:32-33`, `:448-455`). The server force-terminates after 5 minutes. |
| Static IP runners (§8.4.2) | Need GitHub Enterprise Cloud, though larger runners also exist on Team. Not on macOS or with Azure private networking. Ranges are dropped after 90 days unused. |

**D41. The setup action uses one bash installer.** §8.4.3 says bash and PowerShell steps. Git Bash is on every hosted
runner, including Windows, so one `shell: bash` script covers all of them, with less to test.

**D42. The binary installs through `install.sh`, with a `BASE_URL` override** so CI can install a build of the current
commit from a local directory.

**D43. `cosign` signs `checksums.txt` in the release workflow, but the action does not verify it.** §8.4.3 makes this
conditional, and verifying would mean installing cosign on the runner. The checksum check is on by default.

**D44. The summary never shows arguments.** It names the program and subcommand only, because `-var` can carry secrets.

**D45. Network-policy detection is unverified.** The test account has no network policy, so 390432 could not be
reproduced. `doctor` also matches the documented message text as a fallback. This is the one place matching uses text.

**D46. A short cancellation window.** Terraform has 10 s from SIGINT to the process-tree kill, which is often not enough
to finish a graceful stop. This is why the lock is left held in that case and the docs cover recovery.

**D47. The reference workflow in §8.4.4 is not valid YAML as written.** `concurrency: { group: tf-${{ github.workflow }}-prod, ... }`
puts `${{ }}` braces inside a flow mapping, which a YAML parser rejects. `examples/github-actions/terraform.yml` uses block
style. Everything else matches the spec.

**D48. UUIDv7 is strictly increasing within a process.** Version listings and GC order by `VERSION_ID`, but plain UUIDv7
sorts randomly within a millisecond, and repeated test runs caught a listing with the wrong newest version. `ids.V7` now
uses `rand_a` as a sequence (RFC 9562 §6.2). Across replicas, order follows the clock, which is safe in practice because
writes to one state are serialised by its lock and are seconds apart.

**D49. e2e clients use separate plugin caches.** Clients run in parallel, and a shared `TF_PLUGIN_CACHE_DIR` let one read a
provider package another was still writing, which failed every time on a cold cache. CI's macOS job hit it first.

**D50. Release tags are checked, and only stable tags move the major tag.** `.github/scripts/release-version.sh` refuses
anything that is not semver. `v0.1.0` moves `v0`, `v1.2.3` moves `v1`, and `v1.0.0-rc.1` moves nothing and is published as a
prerelease. The spec only described `v1`.

**D51. The release image covers linux/amd64 and linux/arm64.** The Dockerfile cross-compiles in its build stage, so arm64
needs no emulation.

**D52. `integration` skips rather than passes without credentials.** It used to show green with every step skipped.

**D53. Docs-only changes skip the long CI jobs, and `ci-ok` and `action-ok` are the required checks.** A workflow-level path
filter leaves required checks pending forever, and a skipped matrix job reports as `e2e`, not `e2e (ubuntu-latest)`. So every
workflow starts, `changed-code.sh` decides, jobs skip themselves, and a gate job that always runs reports one result. The
gate fails on anything but `success` or `skipped`, and if the `changes` job itself did not succeed. The script is local
rather than `dorny/paths-filter`, so it can be tested and needs no pinning, and it runs everything when unsure.

**D54. `action/setup` resolves major tags.** A release only exists under its full version, so `@v1` would have asked for
`/releases/download/v1/` and got a 404. A major tag now resolves to the newest stable release using `git ls-remote`, which
needs no token. The cache key uses the resolved version, so `@v1` picks up new releases. Anything that is not a version,
such as `@main`, fails with a clear message. The action's CI used to pass an explicit version, which is why this was missed.

**D55. A stable release needs a changelog section.** `check-changelog.sh` runs before anything is built or published, so a
forgotten changelog fails the release cleanly. Prereleases skip it, because their contents may still change. A tag is
immutable under the ruleset, so a failed tag means a new version number, not a retry of the same one.

### Open: not verified in this build

- **`github-wif`, the real Actions workflows and CI itself have not run.** They need a push to GitHub, an OIDC service
  user and the `integration` environment. The workflow files were only parsed as YAML, not run. Everything they exercise was tested
  locally with the runner's variables set (scenario 10), and the OIDC fetch against a local HTTP server, but a real
  Snowflake WIF login has not happened.
- **The multi-arch image and the release workflow** have not run. The single-platform image has been built and checked
  in CI, which closes D38.
- **Role isolation** has not run (see M4).

## M8: One-command install

**D56. Terraform owns the Foundation, and `migrate` owns what is inside the schema.** Moving tables into Terraform would
duplicate the schema outside the binary, break version tracking in `SCHEMA_MIGRATIONS`, and leave sidecar users who only
have the binary with no way to upgrade. The cost is two tools with a shared boundary, so grants to `<DB>_SVC` and
`<DB>_READER` are future grants, applied before `migrate`. That also removes the ordering problem that stopped
`bootstrap.sql` running top to bottom. `<DB>_READER` can read any future view, so every view must stay free of raw
state.

**D57. The Foundation's state lives in the backend it helps run (self-hosted).** If a bad apply breaks the warehouse or
roles, the backend can't be used to read the state that would fix them. A separate store, such as S3, would avoid that,
but it brings back the bucket snowstate exists to avoid. The state stays readable in Snowflake tables with admin access,
so the risk is accepted, with `prevent_destroy` on the database and schema and tested recovery procedures in the
runbook.

**D58. `snowstate` orchestrates the real Terraform and never reimplements it.** `install` runs the real binary, and
every step stays documented and runnable by hand, so recovery never depends on the CLI. The Terraform code is embedded
so a binary-only user has it, and is written to a directory the operator keeps, so they can read and commit it.

**D59. `install` uses one user, `SNOWSTATE_SEED`, and a role per step.** The role split limits mistakes, not a stolen
key, because the key holder can use any of its roles. A second user would only help once CI holds a separate state key,
and it adds manual setup, which is what the Seed is meant to minimise. So the user is for Foundation changes only and
never goes on a server.

**D60. Names derive from `database_name` (deviates from §9 and §10 as first written).** Roles, warehouses and users are
account-level, so a unique database alone would leave two Installs sharing `SNOWSTATE_ADMIN`, making an admin of one an
admin of both. A default Install therefore has `TF_STATE_ADMIN`, not `SNOWSTATE_ADMIN`, and the configuration defaults
change to match. This is a breaking change, accepted before v1.0.

**D61. M7 is Deferred (deviates from §14 as first written).** `state_store` still only works in alpha builds, so effort
goes to what exists today. G7, §14.2 and `TestImportBoundaries` stay, because the core staying frontend-neutral is what
keeps the option open, at almost no cost.

**D62. `schema_per_project` and GitHub identity setup leave the shipped SQL (deviates from §5.3 and §8.4.1 as first
written).** `bootstrap.sql` goes away, and neither has a Foundation version yet: the first has a known login failure and
unverified role isolation, the second has never had a real login, and provider 2.22 has no workload identity attribute
on service users. Terraforming them now would encode untested behaviour, so their setup moves to the operator guide,
marked unverified.

**D63. `install` runs `doctor` as `<DB>_SVC`, not `<DB>_ADMIN`.** The admin role owns the tables, so a round trip as
admin would pass even with broken runtime grants, and the fault would first show up during the state move. `<DB>_SVC`
reaches the Seed user through `<DB>_ADMIN`, because a user can activate any role below one it holds. This only means
anything with secondary roles off (D66).

**D64. Hybrid tables need their own privilege (VERIFY outcome).** On a real account, `migrate` failed with `003001`:
`CREATE TABLE` is not enough, and the role must hold `CREATE HYBRID TABLE` on the schema. Future grants on `TABLES` do
reach hybrid tables: `doctor` wrote and deleted a lock row as `<DB>_SVC` with no other grant on `LOCKS`. A user can
activate a role below one it holds, which confirms D63: of this Install's roles, `SNOWSTATE_SEED` holds only
`<DB>_ADMIN`, and it ran as `<DB>_SVC`. Provider 2.22.1 needed no preview features for any resource. The first run of
this had secondary roles on, so it proved nothing (D66). It was re-proven from an empty start with them off.

**D65. The backend block ships disabled, as `backend.tf.disabled` (deviates from §8.5 as first written).** A backend
block in the first apply would point at something that does not exist until `migrate` has run. So it stays out of the
configuration until the state moves, when it is renamed. `-migrate-state` leaves an empty `terraform.tfstate` and a full
`terraform.tfstate.backup`, so both are removed afterwards. Because of this rename, and because the directory also gains
`.terraform.lock.hcl` and `terraform.tfvars`, `install` compares shipped files only, treating `backend.tf` as its
disabled form.

**D66. The Seed user and `<DB>_SERVICE` have secondary roles off (VERIFY outcome, deviates from §10 as first written).**
Snowflake gives a new user `DEFAULT_SECONDARY_ROLES = ('ALL')`, so a session as `<DB>_SVC` also had `<DB>_ADMIN` and the
Seed role. The drills caught this: `doctor` passed with the runtime role's grants revoked. The role split therefore did
not limit mistakes, and `doctor` proved nothing about the runtime role. `DEFAULT_SECONDARY_ROLES = ()` fixes both. A
user from a laptop will often still have them on, so `doctor` should warn (#12).

**D67. `<DB>_ADMIN` is granted to the Seed role (VERIFY outcome, deviates from §10 as first written).** Without it,
recovery fails with `003514`: in a managed-access schema, an object's new owner must sit below the schema owner. It also
puts the Install under `SYSADMIN`, which the Seed promised and did not deliver, because `<DB>_ADMIN`'s tables were out
of reach. The cost is that the Seed role and `SYSADMIN` can now read raw state, which is what an admin needs in a
recovery.

**D68. Terraform cannot restore grants on existing tables (VERIFY outcome, deviates from #10).** It manages future
grants, and those still look correct when the grants on existing tables are gone, so a plan shows no changes.
`<DB>_ADMIN` cannot regrant either: `003509`, a managed-access schema needs the schema owner. The fix is SQL as the Seed
role, in the runbook. Managing `ALL` grants in Terraform would need an apply after `migrate` on every Install, which
isn't worth it for a rare failure.

**D69. Dropping a role removes the grants it issued (VERIFY outcome).** Dropping the Seed role wiped the role chain and
all of the runtime role's access. Dropping `<DB>_ADMIN` also removed the runtime role's table grants. Terraform can't
help until the path to the state is rebuilt by hand, so those procedures are the longest in the runbook. Each was run
from a healthy Install, because a first attempt starting from a broken one hid a missing step.

**D70. Teardown leaves the Seed in place (reads §14 M8 narrowly).** "Teardown leaves nothing behind" means nothing from
the Install: on a real account, 21 resources were destroyed and no `TF_STATE_TEST` objects remained, in each of three
runs. The Seed is per account, and other Installs may use it.

**D71. `snowstate seed` accepts one RSA public key in SubjectPublicKeyInfo form, and the shipped files live in a
`deploy` Go package.** Snowflake key-pair auth only takes RSA, so any other key is refused up front rather than at
login, and a PKCS#1 `RSA PUBLIC KEY` gets a pointer to `openssl rsa -pubout`. A file with more than one PEM block is
refused, so a public key followed by a private one can't slip through. Errors never include the file's contents.
`go:embed` can't reach parent directories, so `deploy/embed.go` embeds `seed.sql` from beside it, and the Foundation
will join it in #12, which is why §3.1 has no separate entry for it.

**D72. `install` asks for approval itself, then applies the saved plan.** Rather than depend on how Terraform's and
OpenTofu's own prompts exit when declined, which wasn't checked, `install` runs `plan -out`, asks for `yes`, and applies
exactly that plan. Only the question is `install`'s: the plan and the apply are Terraform's.

**D73. `install` writes `terraform.tfvars` if it is missing, and runs Terraform with `-chdir`.** The file makes every
later step runnable by hand, and an existing one is the operator's and is left alone. `-chdir` works the same in
Terraform and OpenTofu, and lets the sidecar, which has no working directory option, run Terraform in the Foundation
directory.

**D74. `doctor` warns on secondary roles rather than failing.** People often log in with them on deliberately, so
failing would block normal use. The warning names the extra roles, and says `doctor` can't prove the configured role
alone (D66). `install` doesn't treat it as a failure either, because its Seed user has secondary roles off.

**D75. `install` needs key-pair auth and an unencrypted Seed key for now, and always runs as `SNOWSTATE_SEED`.** The
Foundation's provider block logs in with the Seed key and can't take a passphrase, so both are checked before anything
runs. The user is pinned rather than read from the settings, so `migrate`, `doctor` and the move can't run as someone
other than the user Terraform uses. A relative key path is made absolute, because Terraform runs in the Foundation
directory. `install` takes the account and key from the normal snowstate settings, so a later change can pass another
login method through without changing the engine.

**D76. `install` checks the moved state, and its integration test needs a Seed key (deviates from #12 and §8.5).** After
the move, a plan through snowstate must show no changes before the local copy is deleted, which goes beyond "remove the
local state file" but is the cheapest proof the move worked. A failed move puts the backend block back to disabled, so
running again is safe. The install test needs `SNOWSTATE_IT_SEED_PRIVATE_KEY_PATH` on top of `SNOWSTATE_IT_*`, because
the Seed is a separate user, and skips itself without it. #12 also stopped a second run; #13 replaced that with re-runs
(D77).

**D77. A re-run works out where it is from Terraform and the directory, not from a record of its own.** An enabled
backend means the state has moved, so it plans and applies through snowstate. Otherwise a plan with no changes means an
earlier run applied, so nothing is applied twice. `migrate` is already safe to repeat, and `doctor` is repeated on
purpose, because it only checks. "Repeats nothing that finished" in #13 is read as repeating no changes. Local state
alongside an enabled backend means the move may not have finished, and `install` stops rather than guess, because
`-force-copy` could overwrite state in snowstate. On a real account, `-migrate-state` left `terraform.tfstate` empty and
the state in `terraform.tfstate.backup` (VERIFY outcome), which is what tells an unfinished move apart. If an earlier
run moved the state but couldn't check it, a re-run must get a plan through snowstate with no changes before it deletes
the backup.

**D78. `install` saves its settings in `snowstate.env`.** A re-run after the move needs the runtime role before it can
read any output, because the outputs live in the state it is about to read. The file holds names and a key path only,
and is also what the runbook points at during an outage. Without it, the names derive from `--database`. Differences are
shown with a small line diff in the binary, rather than calling `diff`, which Windows doesn't have. Values are
shell-quoted, so `source` works with spaces in a path. `install` rewrites the file on every run. Because a re-run
connects with the saved names, a change that renames the runtime role or the warehouse must be run by hand.

**D79. The moved `schema_per_project` and GitHub setup is adapted, not copied (deviates from D62).** Its SQL now runs as
the Seed role rather than `SECURITYADMIN`, uses `<DB>_` names, gives `<DB>_ADMIN` `CREATE SCHEMA` on the database, which
`project create` needs and the Foundation doesn't grant, and turns secondary roles off on the GitHub users (D66). None
of it has been run, which the operator guide says. The `migrate` hint only fires on `003001`, a missing privilege, not
on `002003`, which Snowflake also uses for a missing object, and it covers an admin role that is short of a grant, such
as `CREATE HYBRID TABLE` (D64).

## M9: Inventory

**D80. Inventory is extracted when a state is written, in the core, and stored (changes §6.2 in v1.4).**
`STATE_RESOURCES` parsed every current state body on each query, so anything querying it needed the state, which holds
secrets, and it silently left out stage-stored states. Extracting in Snowflake with streams, tasks or a dynamic table
would run a warehouse on a schedule, couldn't handle stage-stored states cleanly, and would put the sensitive-data rules
in SQL. Extracting in the frontend-neutral core covers every state, keeps the rules in one tested place, and gives a
future provider frontend the same behaviour. The cost is a little more work on each write.

**D81. Inventory is kept per version, and a failed extraction never blocks a write.** Per version makes history and
"what changed" queryable, and `gc` keeps its size in step with retention. A state that can't be read, such as one
OpenTofu has encrypted, is saved as before with extraction marked skipped and a reason, because storing state is the
backend's main job.

**D82. Only structure and an allowlist of identifying attributes are captured.** §6.2.1 has the rules. Attribute values
can hold secrets, so the allowlist is short, holds only short strings, and leaves out `id`, which is the most universal
identifier but is sometimes a credential, such as an AWS access key ID. Anything the state marks sensitive is skipped
whatever the allowlist says. Output values are never captured, because Terraform's sensitive flag is easy to forget.
Links between states record only the target's state key, or the backend type for other backends, because a remote
state's configuration can hold a backend password.

**D83. The visualisation reads only `GRAPH_NODES` and `GRAPH_EDGES`.** The storage tables follow the state's shape, with
Dependencies running from an Instance to a Resource, which graph libraries can't draw directly. The graph views resolve
both ends to the same kind of node at two levels, give nodes IDs that hold across versions, and carry parent links for
grouping. Keeping the visualisation on these two views lets storage change without breaking it.

**D84. `STATE_RESOURCES` is built from stored Instances, with a fallback, and keeps its grants.** Migration 2 adds
`STATE_INSTANCES`, `CURRENT_INSTANCES` and Inventory columns on `STATE_VERSIONS`, and replaces `STATE_RESOURCES` with
`COPY GRANTS`, so a reader grant made on the old view survives. The view keeps its columns. Extracted versions come from
`STATE_INSTANCES`, which now includes stage-stored states. Any other inline version, not yet extracted or skipped, falls
back to parsing its body as the view always did, so nothing disappears before `snowstate inventory rebuild`. A Resource
with no Instances is no longer listed, because the view is built from Instances: it manages nothing. Index keys are kept
as Terraform writes them in an address, `0` or `"blue"`, so numbers and strings stay distinct, and a deposed object
keeps its deposed key so it can be told apart from the current one.

**D85. Inventory can never fail a state write.** Text columns in `STATE_INSTANCES` are unbounded, because a long
`for_each` key or a deep module path would otherwise be rejected and roll back the whole write. A skip reason is a fixed
message, because the JSON decoder's own error can quote part of the state. Instance rows are written with the version
insert, which is step 3 in §6.4 rather than a separate step 6, inside the same transaction. Project roles in
`schema_per_project` get `SELECT, INSERT` on `STATE_INSTANCES`, never `UPDATE` or `DELETE`, so Inventory is append-only
like the rest of history. `gc` deletes Inventory rows with their versions, and a restore extracts Inventory from the
restored body. #24 adds Provenance to restores. `inventory.enabled` and the allowlist arrive with #21, and extraction
runs before the no-op check in §6.4, so an identical write is parsed for nothing.

**D86. The graph views have a level column, IDs of their own per kind, and match Dependencies on configuration
addresses.** Real Terraform records a Dependency on a repeated module without the module's keys, as
`module.zone.terraform_data.route`, while its Instances sit at `module.zone["a.b"]...`, so every Instance also stores
its configuration address, and Dependencies resolve on that. A Dependency on a repeated module therefore reaches every
copy. One `LEVEL` column, rather than separate views per level, keeps the visualisation's contract to two views, and
repeating state and module rows at both levels means filtering one level always gives a whole graph. An Instance without
an index key would otherwise share its Resource's ID, which graph libraries can't handle, so Instance IDs end in
`#instance`, or `#deposed:<key>`. Dependencies from deposed objects are left out, because those objects are on their way
out. Module paths are split only between modules, so a key holding a dot, such as `"a.b"`, stays whole.

**D87. Dependencies are resolved in extraction, and dangling ones end at a placeholder node.** Matching on configuration
addresses in SQL linked a Dependency inside a repeated module to every copy, but Terraform records one inside
`module.zone["a"]` on `module.zone.y` without the key, meaning its own copy's `y`. Extraction now resolves each
Dependency to the Resources it means, keeping to the source's own copy wherever their module paths agree, and stores one
row per target with `TO_RESOURCE`, or none when it is gone. This rule lives in Go, where it is unit tested. A dangling
edge would otherwise point at a node that doesn't exist, which Cytoscape, vis and d3 reject or drop, so each one gets a
node of kind `missing`. A Resource whose only object is deposed still counts as a target. `RulesVersion` is 2, because
extraction now captures more, and `INVENTORY_ROWS` counts Instance, Dependency and module rows. Identifying attributes
join the graph with #21, and the graph views are combined in `CONTROL` with #26. Project roles in `schema_per_project`
get table access, as they already do for `STATE_INSTANCES`, because in direct mode they write these rows themselves.

**D88. Identifying attributes are read safely, and the rules version is a fingerprint.** Only allowlisted attribute
names are ever decoded; everything else in an attribute block stays raw bytes. A value is kept only if it is a non-empty
string of 256 characters or fewer, counted in characters, not bytes. Terraform and OpenTofu both record sensitive paths
as lists of steps, and a lone step is read too. Any path counts from its first step, so a nested sensitive value hides
its whole top-level attribute. An empty path means the whole object, and markings that can't be read are treated the
same way: nothing is kept for that Instance, because there's no way to tell what is safe. The real-tool fixtures use
`random_password`, `tls_private_key` and a sensitive input; their secret values were replaced with `SECRET-` markers
before committing, so no real key reaches the repository, while the sensitive markings are exactly as the tools wrote
them. Because the allowlist is configurable, the rules version is the code version plus the sorted allowlist as JSON, so
no two lists share one and changing either marks older Inventory as out of date. The column is called
`IDENTIFYING_ATTRIBUTES`, not identity, because newer Terraform records its own resource identity in state. A Resource
node shows its Instance's identifying attributes only when it has exactly one current object; deposed objects don't
count. `inventory.enabled: false` saves versions with no Inventory, so `STATE_RESOURCES` lists them through the
fallback, as before Inventory existed.

**D89. Outputs keep no value, and a link keeps only a state key.** Real Terraform and OpenTofu both store a
`terraform_remote_state` configuration's password in plain text, unmarked as sensitive, so extraction decodes only the
`address` field, only for the `http` backend, and keeps nothing of it but the path after `/v1/states/`, once it passes
the state key rules; an escaped or traversing path gives no key. The host isn't checked, because an Install can't know
its own public address, so a path that names a local key is matched to it. A `config` the state marks sensitive gives no
key, and if `backend` is marked sensitive or the markings can't be read, the link keeps only its source. Links to other
backends record the backend type. Output types are kept as compact JSON. The real-tool fixtures came from a snowstate
server on loopback with the in-memory test store, so the http backend data is exactly what the tools write. A target is
in the graph only when it is a current state whose current version has extracted Inventory (`GRAPH_STATES`); otherwise
the edge ends at a placeholder the reader owns, `<reader>#state:<target>`, so two readers never share an ID and a
deleted target never clashes with its own history. Links resolve against current states, even in the history views, so a
past version's edge can turn dangling after a later delete; they resolve only within one schema until #26.
`INVENTORY_ROWS` now counts every Inventory row, outputs and links included. `codeVersion` is 5.

**D90. Provenance comes from the sidecar, git is asked narrowly, and nothing doubtful is kept.** Only the sidecar runs
where Terraform does, so only it records Provenance; a server records none. Git is run in the module's directory, which
follows a leading `-chdir=`, and the module path comes from `git rev-parse --show-prefix` rather than comparing
directories, which differ through symlinks such as macOS's `/var`. "Uncommitted changes" covers the module's directory
and new files, but not `.terraform/`, which every run creates; when git can't answer it is unknown (NULL), not clean. A
remote keeps no password, query or fragment, and no user name for http or https, where it is usually a token; an ssh
login name is kept. A URL that won't parse may still hold a credential, so none of it is kept. In GitHub Actions the
run's repository, commit and ref replace git's, its run link names the attempt, and the checkout's module path and
changes are kept only when the checkout is the run's own repository, so a workflow that checks out another repository
doesn't mix the two. On `pull_request` events GitHub's commit is the merge commit it builds, which is recorded as given.
All git calls share one five-second limit, run without optional locks so they never block the operator's git, and are
stopped soon after the limit even if git hangs. Restores record their own Provenance (D91).

**D91. A restore copies its source's Inventory, and its Provenance is `restore`.** The restored version's Inventory is
the source version's, copied by the store in the same transaction (in Snowflake an `INSERT … SELECT`, so the rows never
leave it) rather than built again from the body. Its rules fingerprint is the source's too, so `inventory rebuild` sees
exactly which restored versions are out of date; a source with no Inventory gives a restore with none, left for the
rebuild, and a restore copies the stored Inventory even while `inventory.enabled` is off, since nothing is extracted. The restored version's Provenance has source `restore` and nothing else: the operator is its `CREATED_BY` and
the source version its `RESTORED_FROM`, both shown in `VERSION_PROVENANCE`. The source's repository and commit are not
copied, because the restore was not run from that commit; they are one join away through `RESTORED_FROM`.

**D92. `inventory rebuild` replaces Inventory per version, as the admin role, and trusts the fingerprint.** Each version
is rebuilt in its own transaction: its Inventory columns are updated, then its Inventory rows deleted and written again.
Updating the version's row first takes its lock, so a second rebuild of the same version waits and then deletes the
first one's rows, rather than both adding theirs. A run stopped partway leaves every version either as it was or fully
rebuilt, and the next run picks up where it stopped. A version that can't be loaded, such as one whose stage blob is
missing, is counted as failed and the run carries on, ending with an error that names each one; a refusal from
Snowflake stops it at once, since every other version would be refused too. In `schema_per_project`, project roles have
neither UPDATE on `STATE_VERSIONS` nor DELETE on the Inventory tables (D85), so a rebuild with one fails with a hint
naming the admin role. In a default Install the runtime role `<DB>_SVC` has DML on every table, so a rebuild would work
as it too; the CLI runs it with the admin profile all the same, and the docs name `<DB>_ADMIN`. A role that can't see the tables at all gets Snowflake's "does not exist or
not authorized", which also means a wrong database or schema, so like `migrate` it gets no hint. A version is up to
date when its stored fingerprint equals the current rules', including one stored as skipped: a version's body never
changes and extraction is deterministic, so reading an encrypted state again on every run would only give the same
answer. Changing the rules, or a new code version, makes everything due. `--prefix` matches whole path segments, as
`state list --prefix` does, and states the principal can't administer are left out, as in `state list`. Deleted
states are left out, since `gc` will remove them. The rebuild refuses while `inventory.enabled` is off, rather than
appear to succeed while building nothing. One `INVENTORY_REBUILD` audit row records the options, the counts and any
error. The real-Snowflake test proves the rebuild, and a unit test proves the hint against Snowflake's "insufficient
privileges" error; a refusal on a real lesser role is left to the reader-role checks in #26.

**D93. Combined Inventory views re-resolve links, are rebuilt by `migrate`, and the reader is granted them by hand.** In
`schema_per_project`, `CONTROL` has every Inventory and graph view combined across project schemas with `UNION ALL`,
as `STATE_RESOURCES` was. Each project decides whether a link's target is in the graph from its own `GRAPH_STATES`, so
a link to a state in another project is dangling there; the combined `CURRENT_STATE_LINKS` and graph views resolve it
again against the combined `GRAPH_STATES`. In the graph views that drops the reader's `missing` placeholder, known by
having no parent, and points the `reads state` edge at the real state's node. The project views keep their own
answer, because a project role sees only its own schema. `project create` rebuilt the combined view before, but an
Install upgraded to Inventory already has its projects, so `migrate` now rebuilds the combined views too. They use
`COPY GRANTS`. The Foundation's future grant to `<DB>_READER` covers `BACKEND` only and `schema_per_project` isn't in
the Foundation yet, so the operator guide gives the grants on `CONTROL`. The real-Snowflake tests prove a role with only
the reader's grants reads every view, in a default schema and through `CONTROL`, and no table or stage. They create
that role themselves and skip when `SNOWSTATE_IT_ROLE` can't. Views run with their owner's rights, which is
why the reader reaches project data through `CONTROL` without any grant on a project schema. The real-Terraform check keeps its secret
in `terraform_data`, whose values are typed objects that no allowlist would keep, so it proves nothing reaches the
views by any path; that a sensitive marking wins over the allowlist is proven by the extraction tests on fixtures real
Terraform and OpenTofu wrote, since showing it end to end would need a provider download. `migrate --dry-run` reports
migrations only, not the combined views it would rebuild.

**D94. M8 is done (VERIFY, 2026-12-19).** `TestInstallFromNothing` passed on the trial account with the binary from
`main` after M9: a first install killed at `doctor`, a re-run that finished it, and a later Foundation change. Its
cleanup left no `IT_INSTALL_%` database, role or warehouse. The three recovery drills are not run again: #10 ran them on
the same Foundation code, which the embedded copy is tested to match, and they need `ACCOUNTADMIN`. Re-run them if the
Foundation's roles or grants change.

**D95. Explorer becomes M10 (design interview, 2026-12-19).** The read-only web UI moves into this repo as `explorer/`
and is required for v1.0 (§14.4). It reads views only. Before this, its setup granted `SELECT` on every table, which
let its role read inline state bodies. It runs on SAR with owner's rights, or locally with `externalbrowser` and the
person's own role. `install --explorer` deploys it: Terraform owns the objects around it, and SAR's own tooling deploys
the app, because the provider has no resource for app services. Snowflake builds the app remotely, as SAR documents;
an integration for that build is the account owner's choice, and snowstate never creates one (ADR 0001).
Deferred: a Native App, caller's rights on SAR (until there are protected workspaces), and a Go server.

**D96. Explorer's move into the repo (#33).** Explorer's one commit was imported with `git subtree`, rewritten first to
drop personal details (account ID, username, key and home paths) and its Cortex Code planning note; its uncommitted
estate Resources view came across as a second commit. The demo generator refuses a database unless a `DEMO` or `DEV`
word is in its name, checking the database snowstate will really use: `SNOWSTATE_SNOWFLAKE__DATABASE` when set, else the
config's `snowflake` section. Explorer's Python lint is ruff 0.17.8 with its rules in `explorer/ruff.toml`, so an
upgrade can't change them unannounced. CI runs Explorer's checks when `explorer/` or `.github/` changes; Explorer's
server tests need real Snowflake and skip without `SNOWFLAKE_CONNECTION_NAME`, so CI runs the diff and demo-guard tests
only. A change under `explorer/` still runs the Go jobs too, the safe default until `install --explorer` (#37) settles
what Go code depends on it.

**D97. Explorer's views (#34).** Migration 0003 adds `STATE_SUMMARY`, `LOCK_SUMMARY` and `AUDIT_EVENTS` as §14.4 sets
out, combined in `CONTROL` like the others. Explorer finds backends through `STATE_RESOURCES`, which every snowstate
schema has had since migration 0001, rather than `VERSION_PROVENANCE` as §14.4 first said: that way a schema still on
migration 0001 or 0002 is listed and flagged "needs migration 0003" instead of vanishing, which is what Explorer did for
pre-0002 schemas before. `AUDIT_EVENTS` marks a schema as ready. The UI's `lock_id` field became `lock_ref`, since it
only ever matched lock events up. The hash is unsalted, which is safe because Terraform and OpenTofu lock IDs are
random UUIDs and an ID alone grants nothing without writer rights. VERIFY: Explorer's 22 API tests, which call every endpoint the screens use, pass on the trial account as a
stand-in role holding only `USAGE` on the schemas and `SELECT` on their views (the dev backends aren't part of an
Install, so there is no `<DB>_READER` to use; #37 proves Explorer with the real one), and none of the 13 views shows a sensitive output's value after a
real Terraform and OpenTofu apply.

**D98. Explorer on your own computer (#35).** `uv run local.py --account … --user …` in `explorer/` signs in with
`externalbrowser` and reads with the person's own role (caller's rights). It binds `127.0.0.1` and offers no option to
bind anywhere else. It keeps one connection, because each would need its own browser sign-in, and asks the connector to
cache the ID token, which only takes effect where the account allows it. `explorer/pyproject.toml` lists the same
dependencies as `backend/requirements.txt`, which SAR's build installs, and a test keeps them equal. The first run builds
the UI, so Node.js 22 and npm are needed too, which the ticket's "Python and `uv`" left out: the README says so. When a
role sees no backend, the API names the role and the `<DB>_READER` grant it lacks; a hidden backend, a backend
without readable Explorer views, and a denied read name that grant too. It refuses any Host other than `127.0.0.1` or
`localhost` against DNS rebinding, clears `SNOWSTATE_EXPLORER_*` left in the shell, and rebuilds the UI when its
sources are newer than the build. The cached ID token sits in the OS credential store, which the README says. VERIFY: the launcher serves on
127.0.0.1 only (checked with `lsof`); a browser sign-in itself needs a person at the browser, so it is left for the owner
to confirm.

**D99. Local sign-in uses Snowflake's local-application OAuth (#35).** The first real run of D98 failed on the trial
account: `externalbrowser` is SAML only, and an account without an identity provider rejects it (390190) before any
browser opens. Local Explorer now signs in with the connector's `OAUTH_AUTHORIZATION_CODE` authenticator, which uses
Snowflake's built-in `SNOWFLAKE$LOCAL_APPLICATION` integration and Snowflake's own login page, so any account works
without SSO; `--sso` keeps `externalbrowser` for accounts that have one. That needs connector 3.16 or later, so the
floor is raised in both dependency lists, and the local one adds the `secure-local-storage` extra (keyring) so tokens
are cached across restarts. The same run showed two fixes: the pool was built before its size was set, so local
Explorer opened several connections (one sign-in each), and errors were logged without their cause. Snowflake says the
integration is still being rolled out to all accounts; the README says how to check. VERIFY: on the trial account,
where `SNOWFLAKE$LOCAL_APPLICATION` is enabled, the owner signed in through Snowflake's login page and Explorer loaded.

**D100. SAR's remote build on the trial account (#36).** VERIFY, not settled. Snowflake's docs say "Trial accounts don't
support App Runtime", and the trial account bears that out. Each `snow app deploy` (Snowflake CLI 3.36.0, role
`SNOWSTATE_APP_DEV`, schema `TF_STATE_DEV.APPS`) uploaded the source and created the artifact repository, then failed as
the build started with `370001: Internal error ... 4236166124`. It failed the same way four times: Explorer without
`build_eai`, again without it, Explorer with `SNOWSTATE_UI_BUILD_EAI` (PyPI and npm allowed), and a one-file
standard-library app with no package installs. So the failure isn't about network access, and whether the remote build
reaches PyPI without an integration is still unknown, as is the CPU type: both need a non-trial account. Until then
#39 keeps the hosts an integration would need for PyPI: `pypi.org` and `files.pythonhosted.org` (npm is on SAR's
default list). Two more findings:
- The CLI now requires every `app.yml` command to be an argument list, run without a shell, and the old string commands
  no longer validate. Explorer's `run` is now `["python", "serve.py"]`, and `serve.py` does what the shell line did: it
  puts `.python_packages` on the path and listens on `0.0.0.0:$PORT`. The undocumented `dev` key is gone.
- `snow app teardown` drops the service and its code stage but leaves the `<name>_REPO` artifact repository, so #38's
  teardown must drop that too.
All trial objects were dropped afterwards; none named `*_VERIFY36` remain.
