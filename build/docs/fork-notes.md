# Fork notes (`alex-milla/ARTEX-BT`)

This repository tracks `BaaRai/ARTEX`. Everything upstream ships is integrated
here, plus the local additions documented in `CHANGELOG.md` (Reports /
deliverables, the GitHub self-updater, per-profile context strategies and the
fork's own hardening). This page lists the few places where the fork
deliberately behaves differently, so an upstream upgrade does not silently
change how an existing deployment runs.

## Execution sandbox: `ARTEX_SANDBOX`

Upstream `0.7.1` defaults to `ARTEX_SANDBOX=required`: every `Bash`, custom
command and script tool runs in a per-task `artex-worker` container started by
`artex-runner`, and a task is refused when the runner is unreachable.

A standalone binary/systemd install has no runner, so `required` alone would stop
every task after an update. The fork therefore resolves the mode as:

| `ARTEX_SANDBOX` | `ARTEX_RUNNER_TOKEN` | Effective mode |
| --- | --- | --- |
| `required` | any | `required` |
| `off` | any | `off` |
| unset | set | `required` (Compose always generates the token) |
| unset | empty | `off` (degraded mode, loud startup banner) |

Set `ARTEX_SANDBOX=required` explicitly to make the sandbox mandatory on a
standalone install; the runner, worker and egress-proxy images and the
`docker-compose.sandbox.yml` overlay are shipped as upstream provides them.

## Private model endpoints: `ARTEX_LLM_PRIVATE_POLICY`

Upstream's model URL guard accepts only public addresses unless the exact
`host:port` is listed in `ARTEX_LLM_PRIVATE_ENDPOINTS`. That breaks the Test
button and the model list for the local/LAN profiles this fork is built around
(see `docs/context-strategies.md`).

| `ARTEX_LLM_PRIVATE_POLICY` | Behaviour |
| --- | --- |
| unset / `allow` (default) | loopback and RFC1918/ULA endpoints are reachable |
| `strict` | upstream policy: public addresses, plus `ARTEX_LLM_PRIVATE_ENDPOINTS` |

Link-local, cloud-metadata (`169.254.169.254`, `100.100.100.200`, `fd00:ec2::254`),
unspecified, multicast and reserved ranges are refused in both modes, and the
redirect, proxy and dial-time checks are unchanged.

## Isolation self-test: `ARTEX_STRICT_ISOLATION`

Upstream stops the server whenever the isolation self-test fails. That is
fail-closed and correct inside the Docker image (which creates `/.dockerenv`), so
the fork keeps it there. A **standalone** install (systemd, LXC, Windows, macOS)
starts in the degraded mode with the loud banner and the `degraded` status in
`GET /api/health` instead: `0.0.11-BT` inherited the fail-closed start and a
permission mistake then put the service in a permanent restart loop
(`cannot execute: Permission denied`). Set `ARTEX_STRICT_ISOLATION=1` to ask for a
fatal start anywhere; `ARTEX_ALLOW_UNISOLATED=1` remains the explicit opt-out.

## Key directory: `<install dir>/keys`

`ARTEX_JWT_KEY_DIR` still wins. Left unset, `jwt.key` and `secret.key` live in
`<install dir>/keys` (mode `0700`) instead of `<install dir>` itself. Releases up
to `0.0.11-BT` used the install directory, and the startup lock-down then set it to
`0700`: the agent executor (uid `10001`) could no longer traverse it, so the next
start failed the isolation self-test in a loop. Both key files of an existing
install are adopted automatically on the first start (`server.LockDownKeyDir`,
`auth.loadOrCreateJWTKey`, `db.loadSecretKey`) and `EnsureExecutorTraversal`
restores the `+x` bits of an install directory that already lost them.

## Update restart: the server replaces itself

`ARTEX_UPDATE_RESTART_CMD` (set by `bootstrap-update.sh` to
`systemctl restart artex`) is still honoured, but it is no longer the only way an
install activates the new binary. After install and restore the server runs the
command and then, on unix, `execv`s the binary the installer wrote into its own
PID. That covers a standalone install with no systemd hook, a run under
`start.sh`, and a restart command that returns without replacing the process. The
GUI waits for `/api/health` to report the new version and reloads itself.

## Migrations: reports moved to `0050`

The reports migration shipped as `0018_reports.sql`, then `0027_reports.sql`,
then `0033_reports.sql`. Upstream has since added `0033`..`0049`, so the file is
now `0050_reports.sql` and the numbering stays a single contiguous sequence. On
startup `applyMigrations` renumbers the stored row of an existing install (from
any old name, same file, same checksum) and then applies the upstream backlog.
An install created by `0.0.2-BT`..`0.0.16-BT` upgrades without manual database
work.

The recorded checksum is compared against the file with both LF and CRLF line
endings, so a release built from a Windows checkout (CRLF embedded) and one built
on Linux (LF) accept each other's database. A real edit still differs in every
variant and is refused.

## Storage control

`server_logs` is pure history, so it is bounded in three places: the log sink
collapses identical consecutive lines and prunes the table to 200k rows every
5,000 writes, an hourly sweep applies the operator's retention (default 7 days
and 200k rows, `server_logs_retention_days` / `server_logs_max_rows`), and
**System → System Update → Disk & Storage** shows the disk, database, update and
data-directory usage with one-click cleanups. A checkpoint that cannot be saved
is retried at most three times (or dropped at once on a data/integrity error)
instead of looping forever, the failure that once wrote 48M log rows.

## Localisation

Only `en` (source) and `zh-CN` are shipped. Upstream's `es`, `fr`, `id`,
`pt-BR`, `tr`, `vi` and `zh-TW` dictionaries are not included; every upstream
key is mirrored into `zh-CN`, and `npm run test:i18n` enforces parity for the two
shipped locales.
