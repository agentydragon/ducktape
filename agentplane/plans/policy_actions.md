# Policy Actions from the agent’s point of view

**Draft for discussion.** An agent can ask the user to approve one policy operation with
administrative authority. Approval lets the Action executor make that call. The agent receives
the result and any access the requested binding grants. It never receives an admin credential.

## Example: temporary access

An agent debugging a deployment checks `agentplane egress rules` and finds it cannot use the
diagnostics account. It discovers the `policy` group through `agentplane actions list` and
inspects the grant schema with `agentplane actions show policy/grant`. Given a known set, it
can go straight to one request:

```bash
agentplane actions submit policy/grant --profile action_service \
  --title 'Read deployment diagnostics for 15 minutes' \
  --arguments '{"identity":"self","policy_sets":["k8s-account-diagnostics"],"duration":"15m"}' \
  --wait
```

The set name is illustrative. The agent needs no cluster namespace, Kubernetes manifest or
knowledge of Crossplane. The same request works for other existing PolicySets.

Resolve `self` from the authenticated requester. Before approval, show the user the requester,
target Identity and UID, set names and permissions, absolute expiry and reason. Compute expiry
once at submission. If the deadline passes or the reviewed target or permissions change before
execution, refuse the stale request. A UID alone does not detect an edit to a shared set.

On success, return the binding name, UID, resolved sets and expiry. The agent checks
`agentplane egress rules` for propagation, then uses the credential as usual. It can request
`policy/revoke` with the binding UID to finish early. A denial or timeout is not a grant;
look up the original request before retrying.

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
- How should PolicyService atomically check that reviewed sets are unchanged? The existing grant
  RPC accepts names. It needs a way to reject replacement or edits between review and execution.
- For a one-off permission with no existing set, should the agent request two explicit operations
  or one operation that owns and expires both records?
- Which requests could later be auto-approved? A candidate is a short self-grant of a specific
  reviewed set with a maximum lifetime. A rule matching just the Action name would also cover
  arbitrary sets. Keep shared policy edits and changes to approval authority user-approved.
