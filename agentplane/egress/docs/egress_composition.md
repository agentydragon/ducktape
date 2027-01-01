# Egress policy composition

An Environment presents its workload credential to the egress proxy. The proxy resolves its Identity,
reads that subject's live bindings and evaluates the egress rules in their PolicySets.
PolicyService owns the [policy sets and bindings](../../policy/api/policy_service.proto).
[Egress contract](../SPEC.md#decision) · [Policy sets](../../docs/adr_policy_sets.md)

## Worked examples

[PolicyService](../../policy/SPEC.md#reference-resolution) pins the subject
Identity and ordered PolicySets by UID. Environments sharing that Identity
share its grants. Multiple bindings can expire independently. For Kubernetes
access grant the [account's use set](../../policy/SPEC.md#kubernetes-access)
to the Identity. GitOps owns the account's native roles.

This Crossplane binding combines a GitHub credential with public access.

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicyBinding
metadata:
  generateName: researcher-
  namespace: agentplane-staging
spec:
  forProvider:
    subject:
      identity:
        name: researcher
    policySetRefs: [{ name: github-agentydragon-agent }, { name: public-internet }]
```

## Opt-in public Internet access

`hosts: ["*"]` grants public HTTP(S), including potential data exfiltration.
Review sensitive workloads before explicitly granting
[`public-internet`](../../../cluster/cdk8s/agentplane/egress.py). No staging default,
preset or standing binding selects it. Identity, revocation, method, path,
TLS and address checks still apply. The wildcard excludes private, loopback,
metadata and other special-purpose addresses. It cannot set `credentialRef`
or `clusterInternal`.

## Decided: placeholder-directed matching

A known `agentplane-credential-<name>` placeholder requires a matching grant
for that credential, host, method and path regardless of order. An unrelated
blanket rule cannot authorize it. Without a known placeholder the first match
determines `clusterInternal`. Put internal routes ahead of `public-internet`.
[Decision order and substitution](../SPEC.md#decision)

### Rejected: a priority integer on the binding

First match alone let a broad rule shadow a credential grant by binding name.
Matching the requested credential resolves the conflict without grant priorities.

### Rejected: a profile label selecting Environments

An egress-specific label has no owner across Action approval, Kubernetes access
and egress. [Presets](../../app/docs/launch_presets.md) select reusable sets across rule types.

## A grant after launch is a new binding

The [Identity page](../../frontend/identities/identity_page.tsx) can add sets
with their own expiry to the current Identity. Check all workloads sharing it.
[Grant and revocation checks](../../policy/SPEC.md#grants)

## Where a binding came from, and what ends it

Revoke by observed binding UID and exact owner. Identity-owned grants end with
that Identity. Use the Environment revocation operation for existing Environment-owned grants.
Change Flux-managed grants at their source. [Revocation timing](../../policy/SPEC.md#revocation-timing)

### Rejected: the app renewing a grant like a lease

App availability would control enforcement. A grant must survive an app outage
until its expiry or revocation.

### Rejected: a per-request use counter

A retry, redirect or paginated read can span many requests. A one-shot grant
needs an operation boundary.

## Inference experiments

[Staging defaults](../../../cluster/cdk8s/agentplane/egress.py) select `baseline`
and `inference-experiments` separately. Reusing an Identity preserves its grants.
The latter set grants LiteLLM's shared `cheap-experiments` key, subject to
its model allowlist and spending budget. Check `agentplane egress rules` for
the actual hosts, methods, paths and placeholder. Send the placeholder as
`Authorization: Bearer ...` through the proxy. Override matching `NO_PROXY`
entries (`curl --noproxy ''`). Tokens stay in the egress-credentials namespaces.

Key-management and admin endpoints are not granted. This access is independent of
the workload-authenticated LLM ingress used for an agent's own conversation.
