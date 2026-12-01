# ARTEX-BT

ARTEX is an autonomous penetration-testing platform with a Go backend and a
Next.js web console. All application source lives under [`build/`](build/);
local operator notes and environment files stay outside the repository and are
ignored by Git.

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

## Fresh install

Requires Docker Engine with Compose v2 and buildx (recommended), or Go 1.26 and
Node 22 for a local build.

```bash
git clone https://github.com/alex-milla/ARTEX-BT.git
cd ARTEX-BT
./install.sh            # choose 1) all-Docker
```

Open `http://localhost:8787`, paste the one-time setup token printed in the
logs (`docker compose logs artex | grep "Setup token"`) and choose a password.
For a local binary without Docker, choose option 2; it generates `config.json`
and builds the single binary with the embedded console.

The repository contains source only. `config.json`, `keys/`, `data/`, the
PostgreSQL database and previous reports are local state generated on first run
and are never committed.

## Quick start (from `build/`)

```bash
./install.sh        # Docker or local build (the fresh-install entry point)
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

## Fork-specific behaviour

A few defaults differ from upstream on purpose (sandbox mode, private LLM
endpoints, isolation startup, migration numbering). See
[`build/docs/fork-notes.md`](build/docs/fork-notes.md).

## Releases

Tagged releases (`v*`) publish cross-platform archives and `SHA256SUMS`. Current
release: `v0.0.11-BT`. Tokens and private keys are never included in the source
tree or release archives.
