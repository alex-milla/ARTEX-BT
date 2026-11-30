#!/usr/bin/env bash
# Guards the triage bot's repository summary (.github/scripts/bot.sh,
# repo_context). Every top-level directory must be visible in it: an earlier
# version printed the first 120 tracked paths alphabetically, which stopped at
# config/ and made the bot tell a contributor that docs/ and scripts/benchmark/
# do not exist.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1

eval "$(sed -n '/^repo_context()/,/^}$/p' .github/scripts/bot.sh)"
[ "$(type -t repo_context)" = "function" ] || { echo "repo_context not found in bot.sh"; exit 1; }

out=$(repo_context) || { echo "repo_context failed"; exit 1; }
[ -n "$out" ] || { echo "repo_context printed nothing"; exit 1; }

status=0
while read -r dir; do
  case "$out" in
    *"  $dir/"*) ;;
    *) echo "missing top-level directory in the bot summary: $dir"; status=1 ;;
  esac
done < <(git ls-files | awk -F/ 'NF >= 2 { print $1 }' | sort -u)

# The two paths the truncated list used to hide, asserted by name.
for path in docs scripts/benchmark; do
  case "$out" in
    *"  $path/"*) ;;
    *) echo "missing from the bot summary: $path/"; status=1 ;;
  esac
done

# The bot redacts secrets before sending any reporter-supplied text to the model.
eval "$(sed -n '/^redact()/,/^}$/p' .github/scripts/bot.sh)"
[ "$(type -t redact)" = "function" ] || { echo "redact not found in bot.sh"; exit 1; }

check_redacted() { # $1 = input, $2 = expected fragment
  local out
  out=$(printf '%s\n' "$1" | redact)
  case "$out" in
    *"$2"*) ;;
    *) echo "redaction failed for $1 (expected: $2, got: $out)"; status=1 ;;
  esac
  case "$out" in
    *github_pat_*|*ghp_*|*sk-abcdef*|*AKIAABCDEFGHIJKLMNOP*) echo "secret leaked after redaction: $out"; status=1 ;;
  esac
}

check_redacted 'token github_pat_EXAMPLEEXAMPLEEXAMPLEEXAMPLE here' '[REDACTED]'
check_redacted 'token ghp_abcdefghijklmnopqrstuvwxyz1234567890 here' '[REDACTED]'
check_redacted 'key sk-abcdefghijklmnopqrstuvwxyz here' '[REDACTED]'
check_redacted 'key AKIAABCDEFGHIJKLMNOP here' '[REDACTED]'
check_redacted 'fetch https://user:password@example.com/x now' 'https://[REDACTED]@example.com/x'
check_redacted 'Authorization: Bearer abcdef123456' 'Bearer [REDACTED]'
check_redacted '-----BEGIN RSA PRIVATE KEY-----
abcdef
-----END RSA PRIVATE KEY-----' '[REDACTED PRIVATE KEY]'
check_redacted 'hello world, this is fine' 'hello world, this is fine'

[ "$status" = 0 ] && echo "ok: the bot summary exposes every top-level directory and redacts secrets"
exit "$status"
