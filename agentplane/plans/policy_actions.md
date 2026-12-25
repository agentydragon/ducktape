# Policy Actions from the agent’s point of view

**Draft for discussion.** An agent can ask the user to approve one policy operation with
administrative authority. Approval lets the Action executor make that call. The agent receives
the result and any access the requested binding grants. It never receives an admin credential.

## Example: temporary access

The following commands illustrate the proposed API. The `policy` Action group is not yet available.

An agent debugging a deployment checks `agentplane egress rules` and finds it cannot use the
diagnostics account. It discovers the `policy` group through `agentplane actions list` and
inspects the grant schema with `agentplane actions show policy/grant`. Given a known set, it
can go straight to one request:

```bash
agentplane actions submit policy/grant --profile action_service \
  --title 'Read deployment diagnostics for 15 minutes' \
  --description 'Investigate a failed rollout' \
  --arguments '{"identity":"self","policy_sets":["k8s-account-diagnostics"],"duration":"15m"}' \
  --wait
```

The set name is illustrative. The agent needs no cluster namespace, Kubernetes manifest or
knowledge of Crossplane. The same request works for other existing PolicySets.

Resolve `self` from the authenticated requester. Before approval, show the user the requester,
target Identity and UID, set names and permissions, absolute expiry and reason. Compute expiry
once at submission. If the deadline passes or the reviewed target or permissions change before
execution, refuse the stale request. A UID alone does not detect an edit to a shared set.

Return the Identity name and UID, binding name and UID, resolved sets and expiry. Check
`agentplane egress rules` for propagation. To finish early, request `policy/revoke` for that
binding. The executor passes both name/UID pairs to `RevokeIdentityPolicyBinding` so a
same-named replacement cannot be revoked by mistake.

A timeout leaves the outcome unknown. Recover the original Action with
`agentplane actions get --key KEY`. Executor retries must reuse the Action request ID as the
grant idempotency key and the original absolute expiry. A new submission can create a second
binding. Do not resubmit a denied request.

## First milestone: self-grant and revoke

Start with a known PolicySet and an authenticated Identity. Require explicit user approval
for both operations. Leave discovery and shared policy edits for later.

Before enabling grants, extend `GrantIdentityPolicyBinding` to accept the reviewed UID and
revision for each set. Persist those values with the Action before approval. In the transaction
that creates the binding, PolicyService must reject expired requests, replaced Identities,
and replaced or edited sets. Test a same-UID edit between approval and execution and verify
that no binding is created. A separate executor-side read would leave a race.

This check covers the set at grant time. A binding follows later edits to the same set;
reviewers should see that behavior when they approve the grant.

## Proposed Action group

Use typed Actions backed by [PolicyService RPCs](../policy/v1/policy_service.proto). Start with
the existing [execution profile](../action_service/SPEC.md#session-delegation-actions)
`action_service` for admin operations. PolicyService must authorize the executor for each RPC.

| Agent intent                  | Proposed Actions                                                               | Service operation                                         |
| ----------------------------- | ------------------------------------------------------------------------------ | --------------------------------------------------------- |
| Discover available sets       | `list_sets`, `get_set`                                                         | ListPolicySetNames, GetPolicySet                          |
| Inspect grants                | `list_bindings`, `get_binding`                                                 | Bounded snapshot of WatchPolicyBindings, GetPolicyBinding |
| Use existing sets temporarily | `grant`, `revoke`                                                              | GrantIdentityPolicyBinding, RevokeIdentityPolicyBinding   |
| Administer named records      | `create_set`, `update_set`, `delete_set` and corresponding `*_binding` Actions | PolicySet and PolicyBinding CRUD                          |

Each operation goes through the normal Action decision and audit trail. **Require user approval
for every admin-profile request initially**, including reads. Show the diff and affected bindings
when editing a shared set. Use record UIDs for updates and deletes and the Action request ID as
the create idempotency key. Keep temporary grants separate from standing bindings.

## Decisions still open

- Which discovery reads should later be available under `caller_identity` without approval?
  An agent that doesn't know a set name currently needs approval just to find one.
- Should temporary bindings stop granting access when a set changes after execution?
  That would require readers to check a pinned revision throughout the binding's lifetime.
- For a one-off permission with no existing set, should the agent request two explicit operations
  or one operation that owns and expires both records?
- Which requests could later be auto-approved? A candidate is a short self-grant of a specific
  reviewed set with a maximum lifetime. A rule matching just the Action name would also cover
  arbitrary sets. Keep shared policy edits and changes to approval authority user-approved.
