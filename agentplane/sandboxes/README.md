# Sandboxes

[Sandbox records](api/types.go) live in the [Environments database](../environments/README.md).
The Sandbox Controller reconciles desired state and owns status. EnvironmentService reads
[exact Sandbox identities and execution accounts](../environments/internal/sandboxreader/reader.go)
and serves the canonical `EnvironmentDescriptor` through get, list and watch.
[Management RPCs](../environments/internal/service/management.go) provide template listing,
idempotent creation and [guarded updates](../environments/internal/service/management/access.go)
for suspension, deletion and policy changes.

The Dispatcher reserves budget for automatic wake on send. Environments handles both automatic
wake and explicit resume. See the [lifecycle guide](../environments/lifecycle/README.md) for the
write path and [authority rules](../environments/lifecycle/SPEC.md#authority) for the distinct
Identity, broker and operator grants. Despite its name, `spec.resumePolicy.allowOwnServiceAccount`
opts the Sandbox's exact live Identity into automatic wake from idle suspension only.

`status.operatingMode` is the controller's effective-mode report. It is absent until the controller
first reconciles a new Sandbox, so descriptors expose an unspecified mode and phase instead of
deriving actual state from `spec.running`. Deletion requires an explicitly reported `Suspended` mode;
send-triggered wake work stays queued without a wake deadline until a mode is reported.

`status.idleSuspendBlockers` carries the live runner reasons that prevent autosuspension. Inventory
readers project it as `EnvironmentDescriptor.observed_state.autosuspend_blockers`, preserving reasons and
nullable Session IDs.

`spec.inboxTags` are plain strings with no backing object; a `session_inbox_access` rule targeting
one covers every Sandbox holding it ([messages](../notification_service/docs/agents/messages.md)).

Kubebuilder markers on [`SandboxTemplateSpec`](../environments/templatespec/types.go) shape
`spec.forProvider` in Crossplane's `EnvironmentTemplate` CRD. The
[admission test](../environments/templatespec/test_template_admission.py) exercises the generated CEL
rules on a real API server. Bound every list a rule iterates or sits under with `MaxItems` to stay
within the server's cost budget.

For integration tests, [`SandboxCluster`](testing/kubernetes.py) seeds a running Sandbox in the
Environments database and its Pod on an envtest API server.
[Namespace helpers](testing/sandbox_namespace.py) provide shared Kubernetes fixture operations.
