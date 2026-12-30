# Haku work list

[Design decisions](PLAN.md) · [Console and routine launches](console/TODO.md) · [OAuth](../plans/oauth_architecture.md)

## Permissions

- Test the [finance subset requirement](../cluster/docs/agent_rbac.md) directly.
  Compare effective [Kubernetes permissions](../cluster/cdk8s/test_agent_rbac.py),
  [egress and Actions](../cluster/cdk8s/agentplane/staging_config.py) across both
  presets. Resolve each difference or record an exception. Check BuildBuddy,
  GitHub reads alongside the agent PAT, finance-only health-insurance access and
  [Gaffer branch and PR creation](../cluster/cdk8s/agentplane/test_preset_policy_sets.py).
  Preserve separate GitLab project tokens.
- Reassess `haku-gitlab` and `haku-mailbox` on
  [`claude-ai`](../cluster/cdk8s/agentplane/actions_staging_policies.py).
  Other agents sharing that connection inherit its grants. Verify web-home use
  and provision separate connections before removing shared access. Check
  `haku-agent` and the launched `haku` Sandbox independently.
- Scope GitHub access by repository. Compare proxy path rules with upstream
  installation tokens. Design reviewed mid-session changes and revocation.
- Close [egress gaps](docs/security.md#known-gaps-tracked). Check force-proxy
  selector coverage and direct public egress. Narrow cluster-wide reach to named
  sources, review CI proxy bypasses, route internal traffic through Agentplane
  and restrict DNS.

## Sources and deployment

- Confirm [JWT rotation](../cluster/cdk8s/authentik/jwt_roster.py) mints the
  web-home token for `haku-k8s` with group `haku`.
- Verify [ActivityWatch reads](../cluster/cdk8s/activitywatch/app.py) end to end
  before using time patterns. Add repository triage for open PRs, issues and review
  requests within existing access. Keep `gaffer-private` private. Document each
  source in `haku-state`. For new Google scopes check Airlock drift and re-consent.
- Verify the [AnkiWeb mirror](../cluster/cdk8s/external_creds/app.py) in `haku-sandbox`.
  [A declaration in a parked runtime](runtime/x/managed_agent/self_hosted/deploy/ankiweb-credentials-eso.yaml)
  alone cannot establish delivery. Check for a full first upload to the dedicated
  account **before restarting** the worker. Confirm `/api/sync/status` leaves
  `disabled` before considering mandatory credentials.
- Consider sharing the [egress image scan](../cluster/cdk8s/gitlab/image_automation.py).
  Check both repositories still scan the same image. Weigh webhook latency against
  coupling to `flux-system/agentplane-egress-sidecar`. Keep the ImagePolicy in
  `haku-sandbox`. Verify `accessFrom` and `imageRepositoryRef` before retiring
  any duplicate scan.
- If routing through LiteLLM, assess a [dedicated key](../cluster/cdk8s/litellm/crossplane_keys.py)
  for attribution, budgets and revocation. Relate measured per-run spend to the
  operator’s time budget when choosing research depth.

## Memory and replay

- Test durable notes before compaction. Compare a gated `Stop` reminder when
  state has no new commit with out-of-band extraction on `PreCompact`. Verify
  hook support and ordering in the chosen runtime. Context delivered after
  compaction cannot trigger a save beforehand.
- Measure replay gaps against [transcript collection](../devinfra/claude/plans/transcript_collection.md#conditional-coverage)
  before adding a store outside `haku-state`. Keep Console database access out
  of the sandbox. Compare pulling local JSONL with an authorized export.
  For an SDK loop test the [mirror failure cases](docs/agent_sdk_runtime.md#transcript-replay-checks).
