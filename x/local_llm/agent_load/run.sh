#!/usr/bin/env bash
# Usage: run.sh LABEL IMAGE [basalt serve flags...]
# Start a Basalt candidate on Wyrm2's GPUs with the production pod's memory limits, run agents.py
# against it, and keep requests, samples and logs in $RESULTS/LABEL. Stop the production pod first.
# Environment: RESULTS (default ./results), DRAFTER (default dflash2), AGENTS_ARGS (extra agents.py flags),
# MODELS (default /games/llm-models/basalt-qwen4-nvfp4), PACK (default Qwen4-35B-A3B-NVFP4.basalt).
set -euo pipefail
label=$1
image=$2
shift 2
here=$(dirname "$(readlink -f "$0")")
out=${RESULTS:-$PWD/results}/$label
mkdir -p "$out"
name=basalt-bench-$label
port=18080
docker rm -f "$name" >/dev/null 2>&1 || true
docker run -d --name "$name" --device nvidia.com/gpu=all --network host \
  --memory 52g --memory-swap 52g --shm-size 8g \
  -v "${MODELS:-/games/llm-models/basalt-qwen4-nvfp4}:/models:ro" "$image" \
  "/models/${PACK:-Qwen4-35B-A3B-NVFP4.basalt}" --alias qwen4-35b-a3b-nvfp4-1m --host 127.0.0.1 --port $port \
  --max-context 1048576 --kv nvfp4 --drafter "${DRAFTER:-dflash2}" --answer-room 0 "$@" >/dev/null
echo "$image ${PACK:-Qwen4-35B-A3B-NVFP4.basalt} --drafter ${DRAFTER:-dflash2} $*" >"$out/flags.txt"

ready() {
  curl -fsS -m 3 "http://127.0.0.1:$port/metrics" | python3 -c '
import json, sys
d = json.load(sys.stdin)
states = [r["state"] for r in d.get("replicas") or [d.get("live", {})]]
sys.exit(not all(s in ("idle", "reading", "generating") for s in states))'
}
for i in $(seq 1 120); do
  ready 2>/dev/null && break
  if [ -z "$(docker ps -q -f name="^$name$")" ]; then
    docker logs "$name" >"$out/server.log" 2>&1
    echo "$label: container exited before ready; see $out/server.log"
    exit 1
  fi
  sleep 5
done
echo "$label ready after about $((i * 5)) s"

python3 "$here/sample.py" "http://127.0.0.1:$port" "$name" "$out/samples.csv" &
sampler=$!
read -r -a extra <<<"${AGENTS_ARGS:-}"
python3 "$here/agents.py" --url "http://127.0.0.1:$port" --label "$label" --out "$out/requests.csv" "${extra[@]}" || true
kill $sampler || true
docker logs "$name" >"$out/server.log" 2>&1
docker exec "$name" sh -c 'cat /tmp/.cache/basalt/*/*.log' >"$out/engine.log" 2>/dev/null || true
docker exec "$name" cat /sys/fs/cgroup/memory.events >"$out/memory.events" 2>/dev/null || true
docker rm -f "$name" >/dev/null
echo "$label done"
