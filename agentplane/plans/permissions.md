# Agentplane permissions

**Proposal for review.** Use UIDs for exact references and explicit alternatives for
dynamic selectors. Evaluators already [match UIDs alone](../policy/SPEC.md#where-names-still-matter),
but the [current policy types](../policy/api/policy_types.proto) keep name fields, conjunctive
Environment selectors and a separate `send_message` grant. The YAML below illustrates the
proposed contract, not the current typed grants.

## Who can do what

A PolicyBinding grants its subject the rules of the referenced PolicySets. For
Agentplane records, persist the subject Identity UID, PolicySet UIDs and exact target
UIDs. Keep the owner of the binding separate: ownership determines cleanup, not who
can exercise the grant. An expired or revoked binding contributes no permissions.
Other active grants still apply.

Resolve names in the authoring UI, CLI or declaration controller. Show the resolved
UID before approval and commit that same UID. A rename leaves access intact. A
same-name replacement gets a different UID. A reconciler configured to follow
replacements must [write a new pin](task_dag.md#uid_canonical_references--use-uids-as-canonical-references-and-names-for-lookup).
A policy reader never resolves a missing pin by name. Audit records can retain names
for display.

The service that owns an operation checks its caller and target. For delegated
requests, check the actor's delegation authority and evaluate grants for the
authenticated effective caller. Record both. For a service-authority Action, evaluate
the service's actual privileges. An `action_auto_approve` match decides whether a
human must approve that Action; it confers no backend grant on the caller.

Keep domain-specific checks: egress still matches destination and request constraints,
and a credential reference pins the Agentplane credential. Kubernetes impersonation
and native RBAC retain their own ServiceAccount, role and namespace semantics. The
[ServiceAccount subject migration](task_dag.md#policy_subjects_identity_only--retire-environment-scoped-grants-and-serviceaccount-subjects)
must preserve those grants. External names such as DNS hosts are not Agentplane UIDs.

## Session permissions

```yaml
type: session_access
targetIdentityUid: 10000000-0000-4000-8000-000000000001
operations: [send_message, read]
```

This grants the subject two independent permissions across current and future
Sessions of one execution Identity. A request still addresses one Session by UUID.
The Dispatcher and History use its recorded execution Identity, regardless of where
the Session runs. The example lets the caller message the worker and read its History.
It cannot direct the worker to run a command.

- `send_message` permits delivery to a Session inbox. It implies no read, acknowledgement,
  control or wake permission.
- `read` covers Session records, command receipts and History.
- `control` includes read and can direct the worker to use its privileges. It does
  not imply cross-Identity mail or creation.
- `create` checks the proposed execution Identity. Placement requires an independent
  `bind_session` check. Creation alone gives no subsequent read or control.

Keep [same-Identity behavior and launcher lifetimes](session_send_authority.md#proposed-inbox-rule)
separate from the choice of selector. A worker losing its Environment need not lose
its Identity. Permission to submit a command does not guarantee it can execute.

## Environment permissions

Use a nonempty `anyOf` list. Each entry selects **one** typed variant (a protobuf
`oneof`). Reject empty, unknown or multiply selected variants. A match grants all
listed operations, so every alternative must be valid for every operation.

```yaml
type: environment
operations: [read, resume, bind_session]
anyOf:
  - environmentBoundToIdentity:
      environmentUid: 20000000-0000-4000-8000-000000000002
      identityUid: 10000000-0000-4000-8000-000000000001
```

**Both must match.** For Environment E and Identity I above, E bound to I matches.
E rebound to J fails, and a different Environment bound to I also fails. Recheck
the binding at the point of use. Never split this variant into two alternatives:
that would authorize both denied cases.

| Variant                      | Matches                                                | Permits `bind_session` in the rule |
| ---------------------------- | ------------------------------------------------------ | ---------------------------------- |
| `environmentUid`             | Only E, regardless of who runs there                   | No                                 |
| `boundIdentityUid`           | Any Environment currently bound to I                   | Yes                                |
| `boundToSelf`                | Any Environment bound to the effective caller Identity | Yes                                |
| `environmentBoundToIdentity` | E only while bound to I                                | Yes                                |
| `environmentBoundToSelf`     | E only while bound to the effective caller Identity    | Yes                                |

By contrast, this grants read when **either** condition holds:

```yaml
type: environment
operations: [read]
anyOf:
  - environmentUid: 20000000-0000-4000-8000-000000000002
  - boundIdentityUid: 10000000-0000-4000-8000-000000000001
```

The last two combined variants preserve the [existing matcher](../controlplane/environments/client/access/policy.go)
without a general expression language. Self requires an authenticated Identity.
A missing binding cannot satisfy an Identity predicate. Placement still checks the
Session's execution Identity, generation and exact destination.

## Migration and review

1. Inventory persisted rules, declaration writers, clients and rollback readers by
   selector. Compare allowed and denied requests under both evaluators, including
   same-name replacement, rebind, revocation, shared hosts and detached Sessions.
   A missing policy snapshot must fail closed.
2. Deploy readers before writers. Backfill only verified pins. A legacy name-only
   Environment selector [no longer matches](../policy/client/resolution/records.go). Ask its owner to pin one reviewed incarnation or explicitly manage
   replacement via a reconciler. Neither resolving today's name nor dropping a
   conjunction preserves the old contract.
3. Add `send_message` as an independent Session operation. Continue evaluating existing
   `send_message` grants with Environment targets against live placement. Require explicit approval for
   Identity-wide grants. A tag or `allSandboxes` grant has no automatic translation.
   Review who can change group membership before replacing tag-based workflows.
4. Retire each old rule form only after its last consumer, writer and rollback
   dependency is gone. Before rolling back readers, stop new writers and withdraw
   unsupported rules without substituting broader ones. Preserve historical
   attribution, accepted receipts and idempotency keys.

**Review question:** adopt the finite variants above and consolidate direct mail
under `session_access`, or keep separate inbox rules? The recommendation is to
consolidate direct grants and retain legacy selectors until their users migrate.
This proposal adds neither an all-Identities wildcard nor editable Identity tags.
