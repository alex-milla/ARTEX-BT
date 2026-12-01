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

Upstream stops the server whenever the isolation self-test fails. Where the host
cannot isolate agents at all (a non-root systemd unit, Windows, macOS) the fork
keeps its historical behaviour: the server starts in the degraded mode with the
loud banner and the `degraded` status in `GET /api/health`. The start is fatal
when isolation is expected to work (Linux with the privilege drop) or when
`ARTEX_STRICT_ISOLATION=1` is set.

## Migrations: reports moved to `0027`

The reports migration shipped as `0018_reports.sql`. Upstream then added
`0018`..`0026`, so the file is now `0027_reports.sql` and the numbering stays a
single contiguous sequence. On startup `applyMigrations` renumbers the stored
`0018_reports.sql` row of an existing install to `0027_reports.sql` (same file,
same checksum) and then applies the upstream backlog `0018`..`0026`. An install
created by `0.0.2-BT`..`0.0.10-BT` upgrades without manual database work.

## Localisation

Only `en` (source) and `zh-CN` are shipped. Upstream's `tr`, `vi` and `pt-BR`
dictionaries are not included; every upstream key is mirrored into `zh-CN`, and
`npm run test:i18n` enforces parity for the two shipped locales.
