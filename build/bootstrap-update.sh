#!/usr/bin/env bash
# ARTEX one-time bootstrap update for a self-hosted Linux server (e.g. /opt/artex-en).
#
# Usage (from the install directory):
#   ARTEX_UPDATE_REPO=owner/repo ARTEX_UPDATE_BRANCH=main ./bootstrap-update.sh
#
# The release mode verifies SHA256SUMS from the GitHub Release. Branch mode has
# no published checksums, so it requires either ARTEX_UPDATE_BRANCH_SHA256
# (the expected sha256 of the downloaded ZIP) or the explicit opt-in
# ARTEX_UPDATE_ALLOW_UNVERIFIED=1.
#
# It fetches the latest GitHub release (or the branch source when MODE=branch),
# verifies SHA256SUMS when present, smoke-tests the new binary, swaps it
# atomically and restarts artex.service when systemd manages it. config.json,
# keys/, data/ and user skills are never touched. After this first manual run,
# further updates are done from the GUI: System → System Update.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok()   { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*"; }
die()  { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

REPO="${ARTEX_UPDATE_REPO:-${1:-alex-milla/ARTEX-BT}}"
BRANCH="${ARTEX_UPDATE_BRANCH:-main}"
MODE="${ARTEX_UPDATE_MODE:-release}"
BRANCH_SHA256="${ARTEX_UPDATE_BRANCH_SHA256:-}"
ALLOW_UNVERIFIED="${ARTEX_UPDATE_ALLOW_UNVERIFIED:-0}"
[ -n "$REPO" ] || die "set ARTEX_UPDATE_REPO=owner/repo (or pass it as the first argument)"
[[ "$REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "repo must be owner/repo"
case "$MODE" in release|branch) ;; *) die "ARTEX_UPDATE_MODE must be release or branch" ;; esac
case "$ALLOW_UNVERIFIED" in 0|1) ;; *) die "ARTEX_UPDATE_ALLOW_UNVERIFIED must be 0 or 1" ;; esac
if [ -n "$BRANCH_SHA256" ] && [[ ! "$BRANCH_SHA256" =~ ^[0-9a-fA-F]{64}$ ]]; then
  die "ARTEX_UPDATE_BRANCH_SHA256 must be a 64-character hex sha256"
fi

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v unzip >/dev/null 2>&1 || die "unzip is required"
[ -x ./artex ] || die "run this script from the ARTEX install directory (./artex not found)"

GOOS_TAG="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64|amd64) GOARCH_TAG=amd64 ;;
  aarch64|arm64) GOARCH_TAG=arm64 ;;
  *) die "unsupported architecture: $(uname -m)" ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# --- backup first -----------------------------------------------------------
BACKUP_ROOT="${ARTEX_BACKUP_DIR:-$PWD/.update/backups}"
BACKUP="$BACKUP_ROOT/bootstrap_$(date +%Y%m%d_%H%M%S)"
mkdir -p "$BACKUP"
cp -p ./artex "$BACKUP/" 2>/dev/null || true
[ -f VERSION ] && cp -p VERSION "$BACKUP/" || true
if [ -d skills ]; then cp -a skills "$BACKUP/"; fi
ok "backup written to $BACKUP"

# --- GitHub API -------------------------------------------------------------
api() { curl -fsSL -H 'Accept: application/vnd.github+json' -H 'User-Agent: artex-bootstrap-updater' "$1"; }

ARCHIVE="$TMP/release.zip"
CHECKSUMS="$TMP/SHA256SUMS"
TAG=""

if [ "$MODE" = release ]; then
  info "looking up the latest release of $REPO"
  RELEASE_JSON="$(api "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null || true)"
  if [ -n "$RELEASE_JSON" ]; then
    TAG="$(printf '%s' "$RELEASE_JSON" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
    ASSET_URL="$(printf '%s' "$RELEASE_JSON" | tr ',' '\n' | grep 'browser_download_url' | \
      grep -F "$GOOS_TAG" | grep -F "$GOARCH_TAG" | grep -F '.zip' | \
      sed -n 's/.*"browser_download_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
    SUMS_URL="$(printf '%s' "$RELEASE_JSON" | tr ',' '\n' | grep 'browser_download_url' | \
      grep -F 'SHA256SUMS' | sed -n 's/.*"browser_download_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
    [ -n "$ASSET_URL" ] || die "the release has no $GOOS_TAG/$GOARCH_TAG .zip asset"
    info "downloading $ASSET_URL"
    curl -fsSL -o "$ARCHIVE" "$ASSET_URL"
    if [ -n "$SUMS_URL" ]; then
      curl -fsSL -o "$CHECKSUMS" "$SUMS_URL"
      ASSET_NAME="${ASSET_URL##*/}"
      EXPECTED="$(awk -v n="$ASSET_NAME" '$2 == n || $2 == "*"n { print $1 }' "$CHECKSUMS" | head -n1)"
      [ -n "$EXPECTED" ] || die "SHA256SUMS has no entry for $ASSET_NAME"
      ACTUAL="$(sha256sum "$ARCHIVE" | awk '{print $1}')"
      [ "$ACTUAL" = "$EXPECTED" ] || die "SHA256 mismatch for $ASSET_NAME"
      ok "checksum verified"
    else
      warn "the release has no SHA256SUMS asset; the archive is not checksum-verified"
    fi
  else
    warn "no GitHub Release found; falling back to the branch source"
    MODE=branch
  fi
fi

verify_branch_archive() { # $1 = downloaded zip
  if [ -n "$BRANCH_SHA256" ]; then
    ACTUAL="$(sha256sum "$1" | awk '{print $1}')"
    [ "$ACTUAL" = "$BRANCH_SHA256" ] || die "SHA256 mismatch for the branch archive (expected $BRANCH_SHA256, got $ACTUAL)"
    ok "branch archive checksum verified"
  elif [ "$ALLOW_UNVERIFIED" = "1" ]; then
    warn "branch archive is NOT checksum-verified (explicitly allowed)"
  else
    die "branch mode requires ARTEX_UPDATE_BRANCH_SHA256=<sha256> or ARTEX_UPDATE_ALLOW_UNVERIFIED=1"
  fi
}

if [ "$MODE" = branch ]; then
  [ -n "$TAG" ] || TAG="$BRANCH"
  info "downloading source of $REPO@$BRANCH"
  curl -fsSL -o "$ARCHIVE" "https://github.com/$REPO/archive/refs/heads/$BRANCH.zip"
  verify_branch_archive "$ARCHIVE"
fi

# --- extract (refuse zip-slip) ----------------------------------------------
if unzip -Z1 "$ARCHIVE" | grep -Eq '(^/|(^|/)\.\.(/|$))'; then
  die "release archive contains unsafe paths"
fi
mkdir -p "$TMP/src"
unzip -q "$ARCHIVE" -d "$TMP/src"
SRC_ROOT="$(find "$TMP/src" -maxdepth 3 -type d -name skills -print -quit | sed 's|/skills$||')"
[ -n "$SRC_ROOT" ] || die "archive has no skills/ directory"

# --- obtain the binary ------------------------------------------------------
NEWBIN="$TMP/artex.new"
FOUND="$(find "$SRC_ROOT" -type f -name artex -path '*dist*' -print -quit)"
[ -n "$FOUND" ] || FOUND="$(find "$SRC_ROOT" -maxdepth 2 -type f -name artex -print -quit)"

if [ -n "$FOUND" ]; then
  cp -p "$FOUND" "$NEWBIN"
else
  info "no prebuilt binary in the archive; compiling from source"
  command -v go >/dev/null 2>&1 || die "go is required to build from source"
  command -v npm >/dev/null 2>&1 || die "npm is required to build the embedded frontend"
  ( cd "$SRC_ROOT" && npm ci --ignore-scripts && npm run build:static )
  mkdir -p "$SRC_ROOT/server/webui"
  rm -rf "$SRC_ROOT/server/webui/dist"
  cp -a "$SRC_ROOT/web/out" "$SRC_ROOT/server/webui/dist"
  ( cd "$SRC_ROOT" && CGO_ENABLED=0 go build -tags embedui -trimpath -o "$NEWBIN" ./cmd/artex )
fi

chmod 0755 "$NEWBIN"
"$NEWBIN" -h >/dev/null 2>&1 || die "smoke test of the new binary failed"
ok "new binary passed the smoke test"

# --- sync managed files, swap binary ---------------------------------------
if [ -d "$SRC_ROOT/skills" ]; then
  cp -a "$SRC_ROOT/skills/." ./skills/ 2>/dev/null || cp -a "$SRC_ROOT/skills" ./skills
fi
printf '%s\n' "$TAG" > VERSION.new
mv -f VERSION.new VERSION
mv -f "$NEWBIN" ./artex
ok "installed $TAG"

# --- keys live in ./keys since 0.0.12-BT -------------------------------------
# Before, the key directory was the install directory itself and the startup
# lock-down made it 0700, which left the agent executor (uid 10001) unable to
# traverse it and exec ./artex in the isolation self-test. Adopt the keys of an
# older install and make sure the install directory stays traversable.
mkdir -p keys && chmod 0700 keys
for f in jwt.key secret.key; do
  if [ -f "./$f" ] && [ ! -f "keys/$f" ]; then
    mv -f "./$f" "keys/$f" && ok "key $f moved to ./keys"
  fi
done
chmod -R go-rwx keys 2>/dev/null || true
chmod 0755 ./artex 2>/dev/null || true
chmod o+rx . 2>/dev/null || true

# --- remember the repo so the GUI autodetects it ----------------------------
if [ ! -d .git ]; then
  git init -q
  git remote add origin "https://github.com/$REPO.git" 2>/dev/null || true
fi

# --- enable one-click restarts for subsequent GUI updates -------------------
if command -v systemctl >/dev/null 2>&1 && systemctl cat artex.service >/dev/null 2>&1; then
  UNIT_DIR=/etc/systemd/system/artex.service.d
  if mkdir -p "$UNIT_DIR" 2>/dev/null; then
    printf '[Service]\nEnvironment=ARTEX_UPDATE_RESTART_CMD=systemctl restart artex\n' > "$UNIT_DIR/update.conf"
    systemctl daemon-reload
    ok "configured automatic restart for GUI updates"
    systemctl restart artex.service
  else
    warn "cannot write $UNIT_DIR; set ARTEX_UPDATE_RESTART_CMD in the service manually"
    warn "restart artex yourself to activate the new binary"
  fi
else
  warn "systemd unit not found; restart artex yourself to activate the new binary"
fi
ok "bootstrap update complete — further updates: System → System Update in the GUI"
