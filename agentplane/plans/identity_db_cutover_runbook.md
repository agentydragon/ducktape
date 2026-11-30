# Identity database cutover runbook (slice 4.9)

Operator-run, one way, no import, no rollback ([plan](identity_ownership.md#phase-4-slices), slice 4.9). Draft;
nothing here has been run. Items marked **UNVERIFIED** were not read from code or observed. Delete this file
when the checks in step 8 are recorded and `IDENTITY_DB_CLEANUP` starts.

## Accepted loss (operator, 2026-11-30)

- All non-declared staging Identities and their owned bindings (21 on 2026-11-30; recount in step 2).
- UID pins in Sessions, inboxes, grants and Connections stop matching. Retained History stays readable.
- Minutes of refusals for Identity-subject callers between the new Policy Controller going ready and the
  provider reconciling the declared five.
- No running Session at cutover, none revived later (operator promise).

## 0. Gate: all must hold before step 1

- [ ] 4.3, 4.6, 4.7a, 4.7b, 4.7c and 4.8 merged **and rolled** on staging with `identity_store: kubernetes`
      (running image tags match the merged commits; manifests and images roll separately, and a new required
      setting crash-loops its pod until the image rolls).
- [ ] `crossplane-provider-agentplane` installed and `Healthy` on staging (its group
      `agentplane.m.allegedly.works` does not collide with the old CRD). The CRD installing beside the old one
      is **UNVERIFIED** until observed.
- [ ] The provider and the Policy Controller images **include the rework that removes `DeclareIdentity` and
      `WithdrawDeclaredIdentity`** (operator, 2026-11-30: no Crossplane-only RPCs; the provider uses
      `GetIdentity`, `CreateIdentity` and `DeleteIdentity`). Check the provider package tag and the Policy
      Controller image against that PR's merge commit before the flip. PR: to be linked when it opens.
- [ ] No Session running; every Sandbox Suspended (a running one would be replaced).
- [ ] The flip PR is reviewed, green and **not merged**.

## 1. Pause writers

Nobody creates Identities, Sessions or Connection binds until step 7. The old Identity CRs stay until 4.10,
so a late write to them is lost, not refused.

## 2. Record the "before" list (scratch dir, not the repo)

```bash
kubectl --context staging get identities.agentplane.allegedly.works -A -o yaml > before_identities.yaml
kubectl --context staging get sandboxes -A \
  -o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name} {.spec.identity}{"\n"}{end}' \
  > before_sandboxes.txt
```

Also record every MCP edge Connection and its `bound_identity` (the `claude-ai` Connection pins the old UID).
Which CLI or RPC lists Connections is **UNVERIFIED**; find it first.

## 3. Flip PR contents (Flux)

One PR; its text repeats the accepted loss and "no rollback".

- `identity_store=IdentityStore.DATABASE` in `cluster/cdk8s/agentplane/staging.py` (today `KUBERNETES`).
- The five declared Identities as the provider's kind: `haku-ui`, `haku-ci-egress`, `claude-ai`,
  `haku-agent`, `public-coder-openclaw`.
- `policy_controller_rbac.py` drops the `identities` rule.
- `identity_claims` on for the Sandbox Controller, Dispatcher and MCP edge (off today: for example
  `runner_gateway_workload.py` and `mcp_edge.py`). `claim_owners` (sandbox-controller=sandbox,
  sessions=session, mcp-edge=connection) must match the SVIDs those services present; check before merging.
- The old `Identity` CRD is **not** removed here; 4.10 removes it.

## 4. Merge and roll

The operator merges the flip PR. Flux applies the manifests; the images already hold the code. The Policy
Controller rolls with `maxUnavailable=0`. Watch:

```bash
kubectl --context staging -n agentplane rollout status deploy/policy-controller
```

Old replicas serve the old CRs until the last one is gone, so the backends do not mix. That is the plan's
claim from the readiness rule; **UNVERIFIED** end to end.

## 5. Window

Expect refusals from Identity-subject callers (standing workloads, Connections) until the provider reconciles
the five declared Identities. Do not intervene for minutes. If it does not reconcile, read the provider pod
log and the objects' `status.conditions`, then fix forward.

## 6. Provider and records

- [ ] The five objects are `Ready` and `Synced`; each `status.atProvider.uid` equals the record UID returned by
      `WatchIdentities`.
- [ ] Re-applying an unchanged manifest keeps the UID.

## 7. Owners, rebinds and end-to-end checks

- [ ] Rebind the `claude-ai` Connection to the new Identity (tokens are refused with
      `Identity is missing or no longer current` until then).
- [ ] Start one Sandbox under `claude-ai` and one under `haku-agent`: each shows a `WorkloadCredential` naming
      the new UID and its SVID resolves. The 4.7a worker read this from code; it is not yet observed.
- [ ] Standing workloads (`haku-ui`, `haku-ci-egress`) authenticate unchanged.
- [ ] Launcher flow works end to end: `CreateIdentity`, grant, `CreateEnvironment`.
- [ ] Deleting an Identity with a registered claim is refused (`FAILED_PRECONDITION`, one
      `PreconditionFailure` per claim) and succeeds after the claim is released.
- [ ] Same-principal `sessions/create` from a Sandbox bound to `claude-ai` (blocked on staging until now for
      lack of such a Sandbox).

## 8. Record and close

Append the observed results (command, output, time) to the plan's follow-ups, close `IDENTITY_DB_CUTOVER` in
the task DAG, then start `IDENTITY_DB_CLEANUP` (removes the Identity CR type, informer, CRD, RBAC, fixtures,
tombstones, and this file).

## If something is wrong

No rollback: fix forward, and the operator recreates Identities (the provider recreates the declared ones).
Reverting the flip PR would not restore the old Identities and would orphan every database record.
