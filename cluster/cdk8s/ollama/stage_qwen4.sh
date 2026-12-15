#!/usr/bin/env bash
# Fetch only this quant. Other variants in the same repository do not fit on the volume.
set -euo pipefail

cd "$1"
revision=$2
first=UD-Q5_K_XL/Qwen4-35B-A3B-UD-Q5_K_XL-00001-of-00002.gguf
second=UD-Q5_K_XL/Qwen4-35B-A3B-UD-Q5_K_XL-00002-of-00002.gguf
verify() {
  sha256sum -c - <<EOF_HASHES
22db74d363c3e30d1c5d6aee2a73cecbf845cb4d072119bafe2b942cd26639a3  $first
936673997e4764f046df6db5b59875c26b2b7cd0dfeb4e369458b02bb9c2f25e  $second
EOF_HASHES
}

exec 9<.
flock 9
if [[ -d UD-Q5_K_XL ]]; then
  verify
else
  env -u HF_XET_HIGH_PERFORMANCE HF_XET_NUM_CONCURRENT_RANGE_GETS=2 \
    hf download unsloth/Qwen4-35B-A3B-GGUF "$first" "$second" --revision "$revision" --local-dir .partial
  (cd .partial && verify)
  mv -nT --no-copy -- .partial/UD-Q5_K_XL UD-Q5_K_XL
  test ! -e .partial/UD-Q5_K_XL
fi
