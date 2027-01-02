# Kubernetes access and temporary grants

For cluster reads from MCP, use `environments__ListEnvironments` and `environments__GetEnvironment`
to find a running Environment bound to your Identity. Visibility alone does not grant execution.
If you have a launch grant and the required Volumes, you can use `environments__CreateEnvironment`.
Otherwise ask the operator for a suitable Environment.

Pass its UID to `processes__GetExecutor` to check the shell and limits. Run the commands below with
`processes__StartProcess`. Follow long commands with `processes__ReadProcess` using the process ID
and next byte offset. Check the exit code; a successful start alone does not mean the command worked.
Never repeat a start after a lost reply.

Run `agentplane egress rules` and read the Kubernetes credential description. It names the
API server, names the explicit ServiceAccount the credential acts as (a preset account in the
Kubernetes accounts namespace, not the ServiceAccount your Pod runs as), and gives the invocation
`kubectl --server <host> --token <placeholder>`. Use the returned host and placeholder on each
`kubectl` command. The proxy impersonates that account; the placeholder itself is inert.

For example, use `kubectl --server <host> --token <placeholder> auth whoami` to confirm which account
a command acts as. It is not your Identity: see the grant section below.

## Check standing access

`kubectl auth can-i --list -n <namespace>` helps discover permissions but can be incomplete. Check
the exact operation before performing it:

```bash
kubectl auth can-i get pods --subresource=log -n <namespace>
kubectl auth can-i create pods --subresource=exec -n <namespace>
```

Include the resource name for a named-resource grant; omit `-n` for cluster-scoped resources.
A named ServiceAccount TokenRequest can have its own RBAC grant; check its exact scope when the
task calls for one. A preset or selectable grant catalog does not prove current access.

For user-authorized work, use standing access when it safely suffices. Otherwise check an
appropriate auto-approved Action before submitting an Action requiring manual approval. When the
task needs a missing verb repeatedly, request a temporary binding to another Kubernetes account
(below) instead of one approval per call.

## Kubernetes admin Actions

The `kubernetes_admin` group performs operations under linked operator authority. Its presence
in the catalog does not grant an alternate ServiceAccount or establish auto-approval. Discover the
chosen operation with `agentplane rpc actions GetAction '{"groupKey":"kubernetes_admin","actionKey":"ACTION"}'`. Examples
include `pods_log`, `pods_exec`, and `resources_get`.

Check `agentplane rpc actions GetActionPolicy '{}'` against the exact operation and arguments. If manual approval is
needed, explain why your own RBAC and other available routes cannot perform it, and submit only
the missing operation/scope using `/actions/action_lifecycle.md`. For a database
migration check, prefer a read-only query in the named database Pod over an administrative
mutation. Do not read or print secrets as a diagnostic shortcut, impersonate the operator, or use
another account's credentials after a refusal.

## Request a temporary PolicyBinding

When authorized work needs an additional PolicySet, ask for the narrowest existing set and the
shortest useful duration. Ask in plain terms, then submit the grant once the operator agrees or
the task plainly requires it. Do not retry a denied grant under another key or name.

Use the Identity and policy namespace from `agentplane egress rules`.
`kubectl auth whoami` identifies the impersonated account. PolicyService
[requires an Identity subject](https://github.com/agentydragon/ducktape/blob/devel/agentplane/policy/SPEC.md#grants)
even for a PolicySet granting use of that account. Find existing sets with `policy__ListPolicySetNames`
and read one with `policy__GetPolicySet`. Call them directly: they run as your Identity. From a shell, use
`agentplane rpc policy ListPolicySetNames '{}'` and `agentplane rpc policy GetPolicySet '{"name":"NAME"}'`.

Apply the binding with `kubernetes_admin` `resources_create_or_update`, using its discovered
argument schema. Identity, `PolicySet` and `PolicyBinding` are PolicyService records that Kubernetes
declares through the Agentplane Crossplane provider (`cluster/providers/agentplane`), so the whole
grant sits under `spec.forProvider`. The manifest is the complete desired state:

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicyBinding
metadata:
  name: <your-identity-name>-<purpose>
  namespace: <policy-namespace>
spec:
  forProvider:
    subject:
      identity:
        name: <your-identity-name>
    policySetRefs: [{ name: <existing-policyset> }]
    expiresAt: "<UTC-RFC3339-instant>"
```

An account-use set grants the account's entire profile. Choose the narrowest
one covering the missing verb. Only GitOps changes native roles. If no account
fits, use a one-off `kubernetes_admin` Action or report the recurring gap.
Use the new placeholder only for commands needing that account. Keep the preset
account for other work.

Use a binding name distinct from your standing binding: replacing that binding would replace its
existing grants. State the requested set and duration in the Action title; durations are usually
under a few hours.

Keep `subject`, `policySetRefs` and `expiresAt` under `spec.forProvider`.
Flat fields under `spec` cannot grant access.

Approval is not a live grant. After execution succeeds, confirm effective access with
`agentplane rpc actions GetActionPolicy '{}'`, `agentplane egress rules`, or the exact `kubectl auth can-i` check.
For egress, use the rules output to make a harmless request through your own proxy before
depending on the grant. Policy changes can take a moment to reach the proxy. An operator can
inspect missing or invalid sets in the app's Policies view. The Policy Controller deletes the
binding at `expiresAt`; if the task finishes sooner, revoke only that temporary binding.
