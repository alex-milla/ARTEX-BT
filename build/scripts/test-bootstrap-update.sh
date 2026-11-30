#!/usr/bin/env bash
# Guards the branch-mode checksum gate of bootstrap-update.sh. Branch downloads
# have no published SHA256SUMS, so the script must fail closed unless the
# operator supplies an expected sha256 or explicitly allows an unverified ZIP.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1

die()  { echo "die: $*" >&2; exit 1; }
info() { echo "info: $*"; }
ok()   { echo "ok: $*"; }
warn() { echo "warn: $*"; }

eval "$(sed -n '/^verify_branch_archive()/,/^}$/p' bootstrap-update.sh)"
[ "$(type -t verify_branch_archive)" = "function" ] || { echo "verify_branch_archive not found"; exit 1; }

tmpdir=".tools/bootstrap-test"
mkdir -p "$tmpdir"
fixture="$tmpdir/fixture.zip"
printf 'not really a zip but stable content\n' > "$fixture"
sha=$(sha256sum "$fixture" | awk '{print $1}')
status=0

# Case 1: no checksum and no opt-in must fail closed.
out=$(BRANCH_SHA256='' ALLOW_UNVERIFIED=0 verify_branch_archive "$fixture" 2>&1); rc=$?
if [ "$rc" -eq 0 ]; then echo "FAIL: unverified branch archive was accepted"; status=1; else
  case "$out" in *"requires ARTEX_UPDATE_BRANCH_SHA256"*) ;; *) echo "FAIL: unexpected message: $out"; status=1 ;; esac
fi

# Case 2: wrong checksum must fail.
out=$(BRANCH_SHA256='0000000000000000000000000000000000000000000000000000000000000000' ALLOW_UNVERIFIED=0 verify_branch_archive "$fixture" 2>&1); rc=$?
if [ "$rc" -eq 0 ]; then echo "FAIL: bad checksum was accepted"; status=1; else
  case "$out" in *"SHA256 mismatch"*) ;; *) echo "FAIL: unexpected message: $out"; status=1 ;; esac
fi

# Case 3: correct checksum must pass.
out=$(BRANCH_SHA256="$sha" ALLOW_UNVERIFIED=0 verify_branch_archive "$fixture" 2>&1); rc=$?
if [ "$rc" -ne 0 ]; then echo "FAIL: correct checksum was rejected: $out"; status=1; fi

# Case 4: explicit opt-in passes with a warning.
out=$(BRANCH_SHA256='' ALLOW_UNVERIFIED=1 verify_branch_archive "$fixture" 2>&1); rc=$?
if [ "$rc" -ne 0 ]; then echo "FAIL: explicit opt-in was rejected: $out"; status=1; else
  case "$out" in *"NOT checksum-verified"*) ;; *) echo "FAIL: missing warning: $out"; status=1 ;; esac
fi

rm -rf "$tmpdir"
[ "$status" -eq 0 ] && echo "ok: branch archive checksum gate fails closed and accepts verified/opted-in archives"
exit "$status"
