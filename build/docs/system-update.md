# GitHub self-update

ARTEX can update itself from your own GitHub repository. The engine is written
in Go (`server/updater.go`, `server/updater_manifest.go`) and the GUI lives at
**System → System Update**. No PHP or external runtime is involved.

## First update (manual, on a self-hosted Linux server)

From the install directory (for example `/opt/artex-en`):

```bash
export ARTEX_UPDATE_REPO=owner/repo          # your GitHub fork
export ARTEX_UPDATE_BRANCH=main              # or your working branch
export ARTEX_UPDATE_MODE=release             # release | branch
# branch mode only:
export ARTEX_UPDATE_BRANCH_SHA256=<sha256-of-the-zip>   # or ARTEX_UPDATE_ALLOW_UNVERIFIED=1
./bootstrap-update.sh
```

The script:

1. backs up the current `artex` binary, `VERSION` and `skills/`;
2. downloads the latest GitHub release asset matching
   `<os>/<arch>` (or the branch source when `MODE=branch`);
3. verifies `SHA256SUMS` and fails closed when the release ships checksums but
   no entry matches the asset; in `branch` mode it requires
   `ARTEX_UPDATE_BRANCH_SHA256` or the explicit `ARTEX_UPDATE_ALLOW_UNVERIFIED=1`
   opt-in, and refuses unsafe ZIP paths;
4. smoke-tests the new binary (`artex -h`) and swaps it atomically;
5. records the repository as `origin` so the GUI autodetects it;
6. when `artex.service` exists and the directory is writable, installs a
   systemd drop-in setting `ARTEX_UPDATE_RESTART_CMD=systemctl restart artex`
   and restarts the service.

`config.json`, `keys/`, `data/` and user-created skills are never touched. If
systemd is unavailable, restart ARTEX yourself after the script prints its
warning.

## Subsequent updates (one click)

Open **System → System Update** in the GUI:

- configure `owner/repo`, branch and mode once (the token is optional and is
  stored encrypted; it is never shown again);
- **Check for updates** compares the installed version with the latest tag or
  branch head;
- **Install Update** downloads, verifies, syncs managed files by SHA-256
  manifest, smoke-tests, swaps the binary and triggers the configured restart;
  the page polls `/api/health` and reloads itself when the new process answers;
- **Force Reinstall** repeats the last known version;
- the **Backups** table restores any of the last 15 `backup_YYYYMMDD_HHMMSS`
  snapshots with one click (a fresh backup is taken before every restore).

## Configuration precedence

`ARTEX_UPDATE_REPO` / `ARTEX_UPDATE_BRANCH` environment variables win over the
values saved in PostgreSQL, which win over the `origin` URL in `.git/config`.
The restart command is read from `ARTEX_UPDATE_RESTART_CMD`. It is no longer
required for the restart to happen: the command runs first (when set), and the
server then replaces its own process with the binary the installer just wrote
(`execv` on the same PID). That covers an install with no systemd hook, a run
under `start.sh`, and a command that exits without replacing the process. Off
unix there is no portable in-place restart; Windows services are restarted by
their own supervisor and the GUI keeps showing "Restart required".
The value is split into whitespace-delimited arguments and executed **without a
shell**: `;`, `|`, `&`, `$`, backticks, redirects, quotes and other shell syntax
are rejected with an error (for example `systemctl restart artex; curl
http://evil.example` is refused). Keep it to a simple command such as
`systemctl restart artex`; wrap anything more complex in your own service unit.
It is launched detached after one second with a 30-second timeout.

## Files created at runtime

| Path | Purpose |
| --- | --- |
| `<installDir>/.update_manifest.json` | SHA-256 of managed files (`VERSION`, `skills/**`). |
| `<installDir>/.update/tmp/` | staging area for downloads and extraction. |
| `<installDir>/.update/backups/backup_YYYYMMDD_HHMMSS/` | binary + managed files + manifest, kept 15. |
| `settings.update_repo`, `update_branch`, `update_mode`, `update_github_token` | GUI configuration; the token is AES-256-GCM encrypted at rest. |

## API reference

All routes require the normal JWT and are registered in `server/server.go`:

- `GET /api/system/update/status`
- `PUT /api/system/update/config`
- `POST /api/system/update/check`
- `POST /api/system/update/install` (`{"force": true}` for reinstall)
- `POST /api/system/update/restore` (`{"name": "backup_YYYYMMDD_HHMMSS"}`)

## Disk and storage control

The **Disk & Storage** card on the same page reports the filesystem, the
database (including the `server_logs` table), the update backups and staging
directory, the data directory (traffic, tasks, sessions, archives, evidence) and
the host's PostgreSQL/journal logs.

- `GET /api/system/storage` returns the breakdown above plus the saved limits.
- `PUT /api/system/storage/config` saves `server_logs_retention_days` (0 = no
  age limit) and `server_logs_max_rows` (0 = no row limit).
- `POST /api/system/storage/cleanup` with `{"action": ...}`:
  - `server_logs`: prune to the saved limits (or `{"all": true}` to empty it)
    and run `VACUUM FULL` so the space returns to the filesystem;
  - `update_backups`: keep the newest `keep` backups (default 1);
  - `update_tmp`: empty the updater's staging directory;
  - `traffic`: run the configured traffic retention now.

`server_logs` is also bounded automatically: identical consecutive lines are
collapsed after 20 repeats, the table is capped at 200k rows by the writer, and
an hourly sweep applies the saved retention. Captured traffic keeps its own
retention (`traffic_retention_days`), and finding evidence is never pruned.
