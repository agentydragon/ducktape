# Request a temporary grant

A grant binds existing PolicySets to your Identity. PolicySets can carry egress rules, Kubernetes
account use and Action auto-approval. Prefer standing access, allowed egress credentials and
auto-approved Actions first. When authorized work still needs an additional set, ask for the
narrowest existing set and the shortest useful duration. Ask in plain terms, then submit the grant
once the operator agrees or the task plainly requires it. Do not retry a denied grant under another
key.

## Choose the PolicySet

Find existing sets with `policy__ListPolicySetNames` and read one with `policy__GetPolicySet`. Call
them directly: they run as your Identity. From a shell, use `agentplane rpc policy ListPolicySetNames '{}'`
and `agentplane rpc policy GetPolicySet '{"name":"NAME"}'`. A grant gives you every rule in the set.
Only GitOps creates or changes sets, so report a missing set rather than asking for a broader one.

## Submit the grant

Request the `policy/GrantIdentityPolicyBinding` Action. Your own Identity cannot write a binding,
so name the operator's Identity as the one to run it. The operator approves, and their Policy admin
grant authorizes the write.

1. Read your Identity's name and UID from `agentplane egress rules`.
2. Look up the operator's Identity with `agentplane rpc policy GetIdentity '{"name":"OPERATOR_IDENTITY"}'`
   and copy `identity.identity.uid`. Ask the operator for the name if your instructions do not give it.
3. Read the live schema and the caller Identity profile with
   `agentplane rpc actions GetAction '{"groupKey":"policy","actionKey":"GrantIdentityPolicyBinding"}'`.
4. Submit once with `agentplane rpc actions SubmitActionRequest @request.json`. From MCP, pass the
   same fields using snake_case to `actions__SubmitActionRequest`.

```json
{
  "idempotencyKey": "<request key>",
  "action": { "group": "policy", "name": "GrantIdentityPolicyBinding" },
  "executionProfileId": "<caller Identity profile>",
  "runAsIdentityUid": "<operator Identity UID>",
  "title": "Grant <policy-set> for 2 hours",
  "arguments": {
    "identity_uid": "<your Identity UID>",
    "identity_name": "<your Identity name>",
    "policy_sets": ["<policy-set>"],
    "expires_at": "<UTC RFC 3339 instant>",
    "idempotency_key": "<grant key>"
  }
}
```

The envelope's `idempotencyKey` identifies the Action request; the `idempotency_key` argument
identifies the binding. Keep both with the task state, and follow `/actions/recovery.md` after a
lost reply. `expires_at` is fixed when you submit, so time spent waiting for approval counts against
it. Durations are usually under a few hours. Omit it only when the operator asked for a grant that
lasts until revoked. State the set and duration in the title.

The operator reviews the target Identity, the set's current rules, the deadline and your reason.
The rules can still change before the Action runs, and later edits also reach active bindings.

## After execution

Approval is not a live grant. After execution succeeds, record the returned binding's UID
(`binding.identity.uid`). Confirm effective access with `agentplane rpc actions GetActionPolicy '{}'`,
`agentplane egress rules`, or the exact `kubectl auth can-i` check. For egress, make a harmless
request through your own proxy before depending on the grant. Policy changes can take a moment to
reach the proxy. An operator can inspect missing or invalid sets in the app's Policies view.

## Extend or revoke

The Policy Controller withdraws a binding after its `expires_at`. To extend access, grant a
replacement with a new deadline and a new grant key, then revoke the old binding once the
replacement succeeds. If the task finishes sooner, revoke the temporary binding.

Revoke with the `policy/RevokeIdentityPolicyBinding` Action, submitted the same way under the
operator's Identity. Pass your `identity_uid` and the binding's `binding_uid`. The optional
`identity_name` and `binding_name` arguments check that the UIDs name what you expect. Revoke only
bindings granted for this task: PolicyService refuses bindings that your Identity does not own and
bindings that Flux manages.
