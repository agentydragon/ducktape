# Actions under the operator's authority

**Proposal.** Operator, 2026-12-31: Actions an agent cannot run by its own Identity should become "possible for
admin user to approve to execute under admins permissions". [Task DAG node](task_dag.md#operator_authority_actions_design--actions-under-the-operators-authority).

First cases: six reflected Actions are offered under the `action_service` profile, and their receivers refuse it, so
an approved request still fails `PERMISSION_DENIED`.

- All five `threads` Actions: [ThreadService](../thread_service/internal/rpc/service.go) admits no service caller but
  the App.
- `egress_rules/GetRules`: [the Rules API](../egress/internal/rules/grpc.go) refuses any caller that is not an
  Identity.

Admin Identities and their grants belong to the [permissions model](permissions.md). Giving the Action Service
blanket operator access instead would let unrelated calls bypass participant checks.

## One shape: a single-use operator grant

The agent submits as itself, with its original provenance, selecting an operator profile. Neither host supplies an
operator credential.

1. The Action Service accepts the profile only for methods whose receiver supports it. It freezes the target
   service, full RPC method, validated arguments including defaults, requesting UID, originating Session or
   Connection grant, and expiry, and rejects a changed binding at dispatch. It requires an explicit operator
   decision even where policy would auto-allow the same method. Denial or expiry ends the request without dispatch.
2. The approval UI shows the disclosure, e.g. "Share the latest 20 messages of thread T **at execution time** with
   agent A in Session S?", with the cursor and other selection fields. A grant for one page excludes a refresh,
   another page and later participation. Reviewing the exact text first needs a separate snapshot flow that pins
   message revisions before approval.
3. The Action Service dispatches as the authenticated executor, keeping the requester as effective Identity with
   Action provenance. The receiver independently verifies that this execution has a matching operator grant before
   applying operator access, e.g. by redeeming it through a narrow authenticated RPC to the Action Service: check
   receiver, execution, requester, method and actual arguments against the approved request, mark the grant used
   atomically, recheck expiry and operator authority, and fail closed on mismatch, replay or verifier outage. An
   execution ID alone proves nothing; the agent never receives a reusable grant.
4. One stored result serves recovery. Its release is bound to the approved recipient and originating context,
   including lookup by idempotency key, watches and history views, and rechecks the live Identity and Session or
   Connection grant. The payload stays out of general receipt listings, notifications and logs. Retention and
   equivalent visibility on downstream copies are defined before the mode is enabled.

A lost submission reply recovers by the original submission key; a lost delivery from the stored result, without
reading the receiver again. If dispatch consumed the grant but no result was saved, the outcome is unknown and a new
query needs fresh approval: a later read might disclose different data.

## Open

- Whether the approved call runs as the admin's own Identity, or as the requester with a verified operator grant as
  above.
- The grant verification protocol and the result retention window, before the first method.
- Tests: policy bypass attempts, argument changes, concurrent redemption, a lost reply, retrieval from a different
  Session of the same Identity.
