# loom

The proposed WorldSet pipeline, current implementations, and open work live in
[PLAN.md](PLAN.md). Loom does not depend on Augur; the historical
[PM-reifier spike](../../finance/augur/x/pm_reifier/README.md) is context, not
an obligation for every Augur provider.

## gym

`x/loom/gym/` scores resolved, dated forecasts with log/Brier and pinball
losses, and asserts model knowledge cutoffs. Archive mode is the default: the
Compose sandbox's only network route is the date-clamped
[Wayback proxy](wayback/proxy/README.md).
The shared-daemon escape remains tracked in [gym/TODO.md](gym/TODO.md).
`--no-archive` runs offline from mounted `/data` and model knowledge as a
baseline:

```bash
LITELLM_API_KEY=... bazelisk run //x/loom/gym:agent_eval_bin -- \
    --model-id glm-4.5 --log-dir /tmp/gym-logs --no-archive
```
