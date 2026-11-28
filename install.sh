#!/usr/bin/env bash
# Repository-root wrapper: run the real installer from build/.
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)/build"
exec ./install.sh "$@"
