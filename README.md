# ARTEX-BT

ARTEX is an autonomous penetration-testing platform with a Go backend and a
Next.js web console. This repository keeps all application source under
[`build/`](build/); the repository root contains this README, the project
documentation in [`md/`](md/) and local operator files in `env/` (ignored by
Git).

## Layout

```text
.
├── README.md          this file
├── build/             application source (Go + Next.js)
│   ├── agent/         agents and prompts
│   ├── server/        HTTP API, orchestration and GitHub updater
│   ├── db/            PostgreSQL schema and migrations
│   ├── web/           Next.js console
│   ├── scripts/       build, verify and release helpers
│   ├── build.sh       cross-platform release builder
│   ├── bootstrap-update.sh  one-time manual update from a GitHub fork
│   └── VERSION        installed release version
├── md/                architecture notes, state and release checkpoints
└── env/               local operator environment (ignored, never committed)
```

## What is included

- **Reports** — agents publish Markdown deliverables with `publish_report`;
  they are stored in PostgreSQL and rendered in **Function → Reports**, with
  workspace import that recovers the originating chat (`conv-<id>`) or task.
- **System Update** — **System → System Update** checks GitHub releases, verifies
  packages, swaps the binary atomically, keeps the last 15 backups and restores
  any of them in one click. The GitHub token is encrypted at rest.
- Upstream ARTEX features: shared browser, Telegram chat bridge, pentest
  knowledge pack, exploitation ledgers, leases, traffic capture and more.

## Quick start

From `build/`:

```bash
./install.sh        # Docker or local build
./build.sh          # build the binary with the embedded web console
go test ./...       # backend tests
npm --prefix web ci && npm --prefix web run build:static
```

The web console listens on `http://localhost:8787` by default.

## Updating from a GitHub fork

For a first manual update on a self-hosted Linux server, run from the install
directory:

```bash
export ARTEX_UPDATE_REPO=owner/repo
export ARTEX_UPDATE_BRANCH=main
./bootstrap-update.sh
```

Afterwards, further updates are one click away in **System → System Update**.
See [`build/docs/system-update.md`](build/docs/system-update.md) for the full
procedure and API reference.

## Localization

The console ships with English (source) and Simplified Chinese. Missing keys
fall back to English. See [`build/web/src/i18n/README.md`](build/web/src/i18n/README.md).

## Releases

Tagged releases (`v*`) publish cross-platform archives and `SHA256SUMS`. Current
release: `v0.0.2-BT`. Tokens and private keys are never included in the source
tree or release archives.
