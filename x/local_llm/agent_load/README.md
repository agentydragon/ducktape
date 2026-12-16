# Agent load harness

Reproduces several coding agents growing long conversations against one OpenAI-compatible server,
then checks that decode recovers. Written to tune Basalt on Wyrm2; results live in
[the inference runs](../../../cluster/docs/inference/runs/).

- `agents.py`: the client. Two agents (default) share a system prompt and each append about 105K fresh
  tokens a turn until about 900K, then make five small turns; then three short requests one at a time
  (`recover`) and eight at once (`burst`). One CSV row per streamed request.
- `sample.py`: every 5 s, Basalt's expert lookups by tier, free VRAM per card and the container's
  anonymous plus shared memory.
- `run.sh LABEL IMAGE [basalt serve flags...]`: starts the candidate in Docker on both GPUs with the
  production pod's memory limits, runs both, and keeps requests, samples, server and engine logs and
  cgroup memory events in `results/LABEL`. Scale the production `basalt` Deployment to zero first
  (suspend the `ollama` Flux Kustomization so it stays down).
- `summarize.py results/*`: decode classified by what the other agent did during it (nothing, decoding,
  or reading a prompt), steady-phase and recovery decode, burst throughput, peak RAM and lowest free VRAM.

```sh
DRAFTER=mtp ./run.sh split4 git.allegedly.works/ducktape-ci/basalt:<tag> --gpu 0,1 --gpu-mode split --max-running 4 --ple-io ram
python3 summarize.py results/split4
```

The decode rate is wall-clock after the first streamed delta, so stalls behind another request count.
Requests carry no session ID, so a pool router may route agents with a shared prefix to one engine.
