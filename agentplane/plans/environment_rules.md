# The `environment` rule type: remaining operations

The rule type, its selectors and the `resume` and `bind_session` operations are built; their
decisions are in [environment rules](../docs/adr_environment_rules.md). This plan holds the selected
operations not built yet, Session creation without an environment, and the positions on #15436.
Creating environments is `AGENT_LAUNCH_POLICY_DESIGN`'s. Action boxes are not targets: a box is not a
Sandbox and has no `spec.identity`, and creating or disposing one stays with the Action Service's
`sandbox` group under `action_auto_approve`.

## Remaining operations

| Operation | Intended authority                                                                            | Current code                                                                                                       |
| --------- | --------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `read`    | the four inventory RPCs and `GetEnvironmentIdentityRecord` on targets not bound to the caller | Identity self-read of the four inventory RPCs is implied and built; the identity-record RPC is ServiceAccount-only |
| `suspend` | `SuspendEnvironment`                                                                          | ServiceAccount manager path                                                                                        |
| `delete`  | `DeleteEnvironment`                                                                           | ServiceAccount manager path                                                                                        |

The operation enum grows to these, and the schema adds:

```text
# environment operations never include the inbox vocabulary
self.type != 'environment' || self.operations.all(o, o != 'send_message')
# settled (operator, 2026-11-11): delete names its Sandboxes
self.type != 'environment' || !self.operations.exists(o, o == 'delete')
  || self.environments.all(e, has(e.sandbox))
```

`delete` only by name is settled (operator, 2026-11-11): a `boundIdentity` target covers
environments that do not exist yet, and deletion loses their workspace and state volumes; naming
them, optionally by UID, makes each grant say what may be lost.

Each refusal keeps the built rule: `NotFound` where the caller cannot read the target, else
`PermissionDenied`, so `read` also decides which refusals reveal a target.

## Session authority and placement

An orchestrator with `resume` and `bind_session` on `worker-1` can resume it. To create a
Session there as its bound Identity `worker`, the orchestrator also needs explicit
[Session create access](../policy/sessionaccess/README.md) to that exact Identity.
The orchestrator receives a creation receipt. Sending input requires `control`;
`WAKE_ON_DELIVERY_DESIGN` covers wake behavior.

Binding a Session to an Environment running as a different Identity remains
[separate work](task_dag.md#cross_identity_session_binding--binding-a-session-to-another-identitys-environment).

## Creating a Session with no environment

Settled (operator, 2026-11-11): an explicit grant, not implied even for a caller creating a Session
as its own Identity. The smallest shape is a `session` rule type whose only operation is `create`,
targeted by Identity:

```yaml
- type: session
  operations: [create]
  identities:
    - self: true # the binding's own subject, as boundIdentity: {self: true}
```

Only `self` is accepted at first; creating a Session as another Identity with no environment waits
for the deferred cross-Identity node. A native placement needs no `session` rule: its `bind_session`
on the target is the grant. The rule type is built under `SESSION_SUBAGENT_DELEGATION`; until it
exists, only privileged callers create a Session with no binding.

## Positions on #15436

- **One operation is the attach grant and the native placement grant: agree, named `bind_session`.**
  Both create a Session–environment binding. Attaching adds no authority and wakes nothing, and one
  operation keeps the two from diverging.
- **`boundIdentity: I` read as "run as I": disagree.** A Session with no environment has no
  binding, so creating one is not an operation on an environment. It is a `session` rule's `create`
  instead.
- **No Session target.** The rule's nouns are environments; a Session is addressed by UUID and by its
  Identity, and policy cannot name a Session before it exists. Whether an Identity may delete its own
  Sessions is Session authority, decided with reads and inboxes under `SESSION_IDENTITY_AUTHZ`,
  alongside who may create them. Until then `DeleteSession` stays privileged, as #15436 proposes.

Under #15436, `ci-daily`'s own Session calls `CreateSession(identity: ci-daily, placement:
central_sampler)`: no binding, so no `environment` rule applies, and it passes only with the `session`
rule above. A future `AttachEnvironment(S, target: ci-build)` (no RPC today) passes when the caller's
Identity is S's, a `bind_session` rule matches `ci-build`, and `ci-build` is bound to S's Identity;
`DetachEnvironment` needs only authority over S.

## Question for the operator

**Session target.** Recommendation above: none; Identity-initiated Session deletion is decided under
`SESSION_IDENTITY_AUTHZ`.
