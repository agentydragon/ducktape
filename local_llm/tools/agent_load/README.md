# Agent load harness

Reproduces several coding agents growing long conversations against one OpenAI-compatible server,
then checks that decode recovers. Written to tune Basalt on Wyrm2; results live in
[the inference runs](../../wyrm2/runs).

- `agents.py`: the client. Two agents (default) share a system prompt and each append about 105K fresh
  tokens a turn until about 900K, then make five small turns; then three short requests one at a time
  (`recover`) and eight at once (`burst`). One CSV row per streamed request.
- `sample.py`: every 5 s, Basalt's expert lookups by tier, free VRAM per card and the container's
  anonymous plus shared memory.
- `run.sh LABEL IMAGE [basalt serve flags...]`: starts the candidate in Docker on both GPUs with the
  production pod's memory limits, runs both, and keeps requests, samples, server and engine logs and
  cgroup memory events in `results/LABEL`.
- `summarize.py results/*`: decode classified by what the other agent did during it (nothing, decoding,
  or reading a prompt), steady-phase and recovery decode, burst throughput, peak RAM and lowest free VRAM.

Set `BASALT_IMAGE` to the full GitLab image reference from the
[Basalt build](../../../.github/workflows/basalt-image.yml) or combine the
Basalt `name` and `newTag` in the [Flux pins](https://github.com/agentydragon/ducktape/blob/rendered/cluster/k8s/ollama/image-pins/kustomization.yaml)
with a colon. Verify the image is available on Wyrm2 before interrupting service.

[Basalt](../../../cluster/cdk8s/inference/README.md#basalt) reserves both GPUs. During an approved maintenance window, let active generations finish, suspend the `ollama` Flux
Kustomization and scale the Basalt Deployment to zero. Wait for the GPUs to
be free. The script removes its container on a normal exit. Check that it is gone
even if the run failed, resume reconciliation and verify that Basalt can complete a tool turn.

```sh
DRAFTER=mtp ./run.sh split4 "${BASALT_IMAGE:?set the full image reference}" --gpu 0,1 --gpu-mode split --max-running 4 --ple-io ram
python3 summarize.py results/split4
```

The decode rate is wall-clock after the first streamed delta, so stalls behind another request count.
Requests carry no session ID, so a pool router may route agents with a shared prefix to one engine.
