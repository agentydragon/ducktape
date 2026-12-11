#!/usr/bin/env bash
set -euo pipefail

# The Lean runtime's mimalloc asks for transparent huge pages. Under the
# kernel's default `defrag=madvise`, a host with fragmented memory then pays a
# direct-compaction stall on each fault and mostly falls back to small pages.
# Measured on the operations CLI: up to 17 s of 44 s wall in the kernel.
export MIMALLOC_ALLOW_THP=0
module_io='{MODULE_IO}'
DEBUNDLE_LEAN_MODULE_IO=
if [[ -n "$module_io" ]]; then
  DEBUNDLE_LEAN_MODULE_IO=$(rlocation "$module_io")
fi
export DEBUNDLE_LEAN_MODULE_IO
exec "$(rlocation '{CORE}')" "$@"
