#!/usr/bin/env bash
set -euo pipefail
exec "$(rlocation "$1")" "$(rlocation "$2")" "$(rlocation "$3")"
