# Kubernetes access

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
a command acts as. It is not your Identity: see [Use another Kubernetes account](#use-another-kubernetes-account).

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
task needs a missing verb repeatedly, request a temporary grant of another Kubernetes account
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

## Use another Kubernetes account

Request the account's use PolicySet through `/actions/grants.md`. The grant names your Identity,
not the Kubernetes account: PolicyService
[requires an Identity subject](https://github.com/agentydragon/ducktape/blob/devel/agentplane/policy/SPEC.md#grants)
even for a set granting use of that account.

An account-use set grants the account's entire profile. Choose the narrowest one covering the
missing verb. Only GitOps changes native roles. If no account fits, use a one-off `kubernetes_admin`
Action or report the recurring gap.

Once the grant runs, `agentplane egress rules` lists the new account's credential and placeholder.
Use that placeholder only for commands needing the account, confirm it with
`kubectl --server <host> --token <placeholder> auth can-i`, and keep the preset account for other work.
