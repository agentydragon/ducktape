# Kubernetes access and temporary grants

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
chosen operation with `agentplane actions show kubernetes_admin/ACTION`. Examples
include `pods_log`, `pods_exec`, and `resources_get`.

Check `agentplane actions policy` against the exact operation and arguments. If manual approval is
needed, explain why your own RBAC and other available routes cannot perform it, and submit only
the missing operation/scope using `/actions/action_lifecycle.md`. For a database
migration check, prefer a read-only query in the named database Pod over an administrative
mutation. Do not read or print secrets as a diagnostic shortcut, impersonate the operator, or use
another account's credentials after a refusal.

## Request a temporary PolicyBinding

When authorized work needs an additional PolicySet, ask for the narrowest existing set and the
shortest useful duration. Ask in plain terms, then submit the grant once the operator agrees or
the task plainly requires it. Do not retry a denied grant under another key or name.

A PolicySet can contain Kubernetes, Action, or egress rules. A `PolicyBinding` attaches existing
sets to one subject, and for egress and Action auto-approval that subject is your Identity: read its
name and namespace from the `identity` line of `agentplane egress rules`. That namespace is the
policy namespace, which holds both the sets and the binding. `kubectl auth whoami` names the
Kubernetes account your credential acts as, which is not your Identity, so do not name a subject
from it. Discover set names with `kubectl get policysets -n <policy-namespace>` if allowed;
otherwise ask the operator instead of guessing or creating a set.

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
    policySets: [<existing-policyset>]
    expiresAt: "<UTC-RFC3339-instant>"
```

`spec.forProvider.subject` names a ServiceAccount as `{namespace, name}` instead, and only when the
sets hold Kubernetes rules: Kubernetes rules selected for an Identity subject report
`SubjectNotServiceAccount` ([Policy Controller](https://github.com/agentydragon/ducktape/blob/devel/agentplane/policy_controller/SPEC.md)).

Your kubectl access is an egress grant: a PolicySet whose egress rule names a credential that acts as
a Kubernetes account. Other accounts with other roles may each have such a set. Find them among the
policy namespace's PolicySets, by an egress rule whose credential's description names a Kubernetes
account and its purpose; set names are deployment-specific, so do not guess them. To act as another
account, request an expiring binding of its set to your Identity. `agentplane egress rules` then
lists that credential with its own placeholder; pass it as `--token` on the commands that need the
account, and keep your preset account for the rest. Choose the account whose roles cover the missing
verb most narrowly. Only GitOps changes an account's roles. If no account fits, use a
`kubernetes_admin` Action for a one-off operation, or tell the operator which recurring verb is missing.

Use a binding name distinct from your standing binding: replacing that binding would replace its
existing grants. State the requested set and duration in the Action title; durations are usually
under a few hours.

Two requests look like they worked and grant nothing. A manifest with `subject`, `policySets` and
`expiresAt` written flat under `spec` is refused, because the served schema declares only
`spec.forProvider` and prunes the rest. A binding naming a ServiceAccount subject can be created and
reconciled, and decides nothing about your egress or Action calls: both are decided by Identity.

Approval is not a live grant. After execution succeeds, confirm effective access with
`agentplane actions policy`, `agentplane egress rules`, or the exact `kubectl auth can-i` check.
For egress, use the rules output to make a harmless request through your own proxy before
depending on the grant. Policy changes can take a moment to reach the proxy. An operator can
inspect missing or invalid sets in the app's Policies view. The Policy Controller deletes the
binding at `expiresAt`; if the task finishes sooner, revoke only that temporary binding.
