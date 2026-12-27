# ADR: Action Service boxes as plain Pods, pending Environment unification

- **Status:** Accepted 2026-10-12. **On its way out:** on 2026-12-26 the operator decided to rebuild
  Action boxes from the Environment machinery, behind one interface with Environments. This ADR
  describes the box path that runs until that refactor lands.
- **Date:** 2026-10-12; status updated 2026-12-26
- **Scope:** the `sandbox__*` Actions ([`action_service/sandbox/`](../sandbox/README.md)),
  Environments, and the Pod recipe both stamp from

## Replacement direction

The [unified Environment API proposal](../../docs/unified_environments.md) works through
the create, command and disposal calls and a phased migration from these boxes.

The operator's words, 2026-12-26: unify Action boxes "with machinery that makes environments in
agentplane - or at least from similar legos", so that Environments and Action-Service-launched boxes
"have a single interface for both of them eventually". A box-style Environment "could totally still
run a runtime. we would just do execution via its exec server, the one sampler uses to run work in
the same place." Quiesce would not apply to it. It could run without persistent
storage. Approval and the Action outcome stay with Actions, and command approval
follows the Environment's acting Identity
([Environment authority](../../docs/adr_environment_rules.md#decisions)).

The operator's current thinking on the tool surface: Actions reflecting the Executor's gRPC
surface replace the `sandbox__*` tools, beside "a workflow for creating environments" and Actions
for "disposing and such".

The API, how boxes join the Environment inventory, Executor access outside a Session, suspend and
resume, and the migration of the `sandbox__*` tools are open
([boundary review](../../plans/service_and_storage_boundaries.md#could-an-action-box-be-an-execution-only-environment)).
New box features wait for the refactor: the idle reaper
([`ACTION_BOX_IDLE_REAPER`](../../plans/task_dag.md#action_box_idle_reaper--delete-action-boxes-nobody-uses))
and the rename
([`ACTION_BOX_RENAME`](../../plans/task_dag.md#action_box_rename--action-boxes-stop-being-called-sandboxes))
both depend on it. Until then agents dispose of their own boxes and the operator clears leftovers.

## Context

Both paths run a workload for an Identity in the same namespace, and already share:

- the Pod recipe [`sandbox_pod.py`](../../../cluster/cdk8s/agentplane/sandbox_pod.py): egress sidecar,
  proxy environment and interception CA;
- the namespace's `default` ServiceAccount with no token mounted;
- a workload registration with PolicyService
  ([`registration`](../../identity/credentials/registration/), holder `Environment` or `ActionBox`)
  and a per-incarnation SVID bound to the Pod UID, mounted into the egress sidecar alone.

They differ in everything else:

|           | Environment                                                | Action box                                   |
| --------- | ---------------------------------------------------------- | -------------------------------------------- |
| Records   | rows in the Environments database                          | none; the Pod's labels and annotations       |
| Templates | Environment templates in the Environments database         | core `PodTemplate`s the Action config offers |
| Runtime   | Environment Runtime; commands through its Executor         | none; commands arrive by `pods/exec`         |
| Storage   | retained state and workspace volumes                       | none beyond the Pod (an emptyDir build home) |
| Lifecycle | suspend, resume, quiesce; seal every Session before delete | create, exec, dispose                        |
| Backends  | Pod, KubeVirt VM                                           | Pod                                          |

## Decision

### 1. Two kinds of workload, one shared Pod recipe

The Action Service provisions its own boxes as **plain Pods**, and Environments keep their own
records and controller. Neither is a client of the other. What they share is the Pod recipe, a
cdk8s library, not a service API.

Rejected in 2026-10: **one sandbox API with an agent and a caller workload.** Every Session host
feature (retained state, runner and control channel, pause and image swap, VM backend) was one a
caller box would refuse. The replacement direction answers this with an Environment that runs a
Runtime without a harness and skips quiesce.

### 2. Two template catalogs; no template is valid for both

- **Environment templates** are records read only by the Environments service: backend, Runtime
  and state volumes, and the Pod or VM shape
  ([template schema](../../controlplane/environments/templatespec/types.go)).
- **Action box templates** are entries in the Action Service's reviewed configuration: a name and
  the description an agent chooses by, each naming a core `PodTemplate` cdk8s renders beside it
  ([`command_sandbox.py`](../../../cluster/cdk8s/agentplane/command_sandbox.py)). The Action Service
  fills in the Pod name, its labels, its registration annotation and `serviceAccountName: default`.
  Rejected: **the Pod spec inline in the configuration.** The image pins
  (`image-pins/kustomization.yaml`) rewrite containers in any object but never inside a ConfigMap
  string, so every box would run the `unset` placeholder tag.

### 3. The egress path is in the template

cdk8s builds the egress sidecar into every template through the shared recipe, so the reviewed
template is the whole Pod and the sidecar's image pin stays with the other image pins. The Action
Service refuses a template that automounts or projects a ServiceAccount token. A box without the
sidecar fails closed: its network policy allows only DNS and the egress proxy, and nothing else
could present its SVID.

Rejected: **injecting the sidecar at create.** It moves the sidecar's configuration into two paths
and makes the reviewed template differ from what runs.

### 4. Boxes run beside Environments

A box is created for the reviewed effective caller Identity. Its registration names that exact
Identity incarnation and is unowned: boxes last until `dispose`, and deleting the Identity only
revokes their credentials. Boxes live in the Environments' namespace, and the Action Service holds
`pods/exec` there. Kubernetes RBAC cannot scope `pods/exec` by label, so that exec also reaches
Environment Pods. Running box commands through the Executor would let the Action Service drop it.

## Consequences

- Box and Environment inventories stay separate until the refactor.
- The Action Service keeps namespace-wide `pods/exec` until box commands go through the Executor.
