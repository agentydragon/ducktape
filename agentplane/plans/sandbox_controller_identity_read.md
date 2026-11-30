# Sandbox Controller reads Identities through PolicyService

Remaining item 4 of [Identity ownership § Readers behind PolicyService](identity_ownership.md#readers-behind-policyservice);
goal: only the Policy Controller holds `identities` RBAC. No API change is needed.

## What the reconciler needs

Only the Identity's name, UID and liveness, plus a change signal. Production already has them:
`environments/cmd/main.go:114-126` starts `identitycache` when `PolicyService` is set and passes it as
`Reconciler.Identities` (`IdentityView`: `Lookup`, `Changed`, `controller.go:35`). `readIdentity`
(`identity.go:30-50`) builds an object carrying only namespace, name and UID; `runtimecredentials.Identity`
(`requests.go:86-93`) reads those and a `DeletionTimestamp` the view never leaves set (`cache.put` drops
deleting Identities). Spec, labels, annotations, owner references, `generation` and `resourceVersion` are
unused. A view change re-enqueues every Sandbox (`identityChangeSource`, `controller.go:1056-1085`).

## What is still on Kubernetes

- **(a) Fallback, confirmed.** `identity.go:46-50` (`r.Get` of the CR) and `controller.go:1044-1045`
  (`Watches(&policyapi.Identity{})`), reachable only with `Identities == nil`, which needs `policy_service`
  unset. `settings.py:79-84` allows that only together with no `environment_service`; cdk8s sets both
  unconditionally (`sandbox_controller.py:252-256`). No production path reaches it. No other
  `policyapi.Identity` use exists in `environments/**` non-test code besides the DTO type in
  `runtimecredentials/requests.go:29,86`.
- **(b) RBAC, confirmed dead.** `identities` get/list/watch at `sandbox_controller.py:379`, asserted at
  `test_sandbox_controller.py:267`. With the view wired, nothing in the controller lists or watches the
  kind. The same rule also grants `policysets`/`policybindings`, which stay (serving's policy reader).
- **(c) Fixtures, confirmed.** The unit reconciler fixtures build `Reconciler{...}` with no `Identities`
  and put Identity CRs in the fake client: `controller_test.go:75-85` (`newReconciler`),
  `identity_test.go` (`testIdentity`, `newIdentityReconciler`), and the literal `Reconciler{}` sites in
  `environment_runtime_credential_test.go:122,632`, `firecracker_test.go:343`, `idle_test.go:221`,
  `firecracker_suspend_test.go:146`, `children_integration_test.go:180,231`. The service-level tests
  already use the real view (`servicetest/launcher.go:23`, `serving/server_test.go:186`).

## Behaviour when an Identity goes (unchanged)

| Event                         | Running workload                                                                                                        | Suspended / no workload                                                               |
| ----------------------------- | ----------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Deleted or terminating        | Kept: an incarnation uses its record's subject (`requests.go:101-123`). A replacement start: `IdentityMissing`.         | `IdentityMissing`, stage `Stopped`; can be rebound.                                   |
| Same-name successor (new UID) | `recorded != desired`: incarnation replaced under the new subject. A delete-then-create passes `IdentityMissing` first. | Next start requests the new UID; a stale owned record is revoked (`IdentityChanged`). |
| Created, or Sandbox rebound   | n/a                                                                                                                     | Change signal re-enqueues; start proceeds.                                            |

Read-your-writes after `CreateIdentity` is not needed: admission (`requireIdentity`) already resolves the
name through the cache's read-through before a Sandbox can name it, and a reconcile that beats the watch
reports `IdentityMissing` until the signal fires. A record in Agentplane's database changes nothing here:
the reconciler sees `{name, UID, live}` and a signal, never CR shape or `resourceVersion`.

## Two seams in the view use that need fixing

These are code defects exposed by relying on the view alone, not API gaps.

1. **Lost wakeups.** `identityChangeSource.Start` takes `Changed()` at the top of each loop turn, after the
   previous turn's list and enqueue, so a change landing meanwhile is lost; a failed `List` is swallowed
   with `continue` (`controller.go:1064-1080`). The manager resync is the default 10 h. Fix: take
   `Changed()` before listing, retry the `List` with `sethvargo/go-retry`.
2. **Stale view aborts the whole reconcile.** `readIdentity` returns `ErrStale` (watch down past
   `StandardGrace`, 30 s), and `Reconcile` returns before suspend or idle handling
   (`controller.go:183-186`), so a long Policy Controller outage stops all lifecycle work, against
   [components roll and fail independently](../docs/principles.md#components-roll-and-fail-independently).
   Nothing but a start needs the Identity. Fix: a stale view gates only starts (`IdentityViewStale`,
   `retryAfter`); `credentialSubject` must treat unknown differently from missing, since its no-record
   `incarnation` case returns `changed` when missing and would replace a live workload.

**Requeue-all is acceptable now:** a cached `List` and one enqueue per Sandbox per Identity change, a few
dozen Sandboxes in staging. If counts grow, add a per-name `Subscribe()` to the cache (cache API only, no
proto) and map it through `sandboxesNaming(identityIndex)`; a `Changed()` payload is not needed before then.
A richer frame is not warranted unless the reconciler starts reading Identity content.

## Slices

Independent unless noted; each its own PR.

1. **Wakeups** (seam 1). Test: a view that changes during an enqueue still enqueues. Staging risk: more
   enqueues only. Rollback: revert.
2. **Stale gates only starts** (seam 2). Tests: stale view keeps a running Pod and still suspends; stale view
   refuses a start; becoming current re-enqueues. Risk: lifecycle behaviour during a Policy Controller
   outage; run the Sandbox system tests covering suspend and resume. Rollback: revert; check a Policy
   Controller restart does not wedge a running Sandbox.
3. **Require `policy_service`, delete the CR fallback.** Go config rejects an unset `PolicyService`;
   `Settings` requires `policy_service` always (`environment_service` stays optional) and drops the
   "reads Identity resources directly" sentence; delete `identity.go:46-50`, the
   `Identities == nil` branch of `SetupWithManager`, `policyapi.Identity` from `runtimecredentials`
   (use `auth.Identity`; drop the `DeletionTimestamp` check), the stale `cache.go:18` sentence, and
   `policyapi.AddToScheme` in `cmd/main.go:63` if nothing else needs it; migrate the fixtures in (c) to
   `policy_controller/testing/policyservice.IdentityView` over the fake client (async: wait on `Lookup` or
   `Changed()`). Python: the settings validator test. Staging risk: none in behaviour, production
   already runs the view; the first rollout with a settings file lacking `policy_service` would fail
   startup, and cdk8s always sets it. Rollback: revert; RBAC is still granted.
4. **Drop `identities` from the Role** (needs 3 deployed). `sandbox_controller.py:379` keeps
   `("policysets", "policybindings")`; update `test_sandbox_controller.py:267`; check
   `agentplane/system_tests/deployment/fixture_chart.py` for a copy. An RBAC change under
   [changes that can break staging](../AGENTS.md#changes-that-can-break-staging): the PR says no
   system test covers Flux-applied RBAC, so staging is the first cluster; after Flux applies, check the
   controller logs for `forbidden` on `identities`. Rollback: re-add the string; no state touched.

After 4: update [Identity ownership](identity_ownership.md) items 4 and 6, the DAG node
`IDENTITY_READERS_BEHIND_POLICY_SERVICE`, and delete this plan.

## Open decisions

- Slice 2: confirm "stale view gates starts only" over today's "stale view fails the reconcile".
- Slice 3 fixtures: real PolicyService view (default, per `STYLE.md` "use the real platform") over a small
  in-package `IdentityView` fake.

## Acceptance

- `rg '"identities"' cluster/cdk8s/agentplane/sandbox_controller.py` finds no Identity resource rule.
- `rg 'policyapi.Identity' agentplane/environments --glob '!*_test.go'` finds nothing.
- A Policy Controller outage longer than the grace leaves running Sandboxes running and suspendable.
