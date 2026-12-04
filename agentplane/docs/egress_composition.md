# Egress policy composition

How `PolicySet`s, `PolicyBinding`s and the Identities workloads act as compose into one egress
decision: the arity between them, what that makes reusable, and what follows from a rule language
with no way to express exclusion. The proxy that enforces the result is <../egress/SPEC.md>.
PolicyService owns the [policy sets and bindings](../policy/v1/policy_service.proto).

## The shape

- **`PolicySet`** is a named, subject-free list of typed rules; the proxy enforces its `egress`
  rules. A rule belongs to exactly one set (N:1), so the set is the unit of reuse, which is why
  `github-agentydragon-agent` is a set rather than a rule.
- **`EgressCredential`** is its own object, unlike a rule, because a credential is referenced by
  many rules across many sets and has no such N:1 relation to any of them. Naming it is also
  what makes its placeholder unique: the placeholder is `agentplane-credential-<name>`, derived and
  never authored, and detection is namespace-global.
- **`PolicyBinding.spec.forProvider.policySets`** is an array of set names, in precedence order. A
  binding may name many sets and a set may be named by many bindings: n:m.
- **`PolicyBinding.spec.forProvider.subject`** names one `Identity`, or one ServiceAccount by
  namespace and name; a subject may be named by many bindings, and a multi-subject grant is one
  binding per subject. The proxy decides by Identity, so a Sandbox's grants name the Identity it
  acts as and not the ServiceAccount its Pod runs as. Kubernetes rules are the exception: they
  need a ServiceAccount subject, and an Identity subject selecting them reports
  `SubjectNotServiceAccount` ([the Identity cutover](sandbox_identity_cutover_2026_11_12/README.md)).

A set on its own grants nothing; a binding grants by existing. The Policy Controller deletes a
binding at its `expiresAt`, so the proxy never handles expiry itself.

### The app writes only 1×N

The app writes each runtime grant as a `PolicyBinding` naming the Identity the Sandbox acts as, for
the operator who asked and for PolicySets of any rule type, with an `ownerReference` on the Sandbox
so deleting the sandbox garbage-collects the grant.

The object's name comes from `metadata.generateName` with the prefix `{sandbox}-`, so the API
server assigns it and a sandbox can be granted any number of times; a name derived from the
sandbox alone would make every grant after the first a 409. Nothing reads a binding back by name:
the app selects by subject and revokes whatever name it was given.

## Worked examples

Several sandboxes run agents; some need GitHub with a token placeholder, some need more on top.
Each gets one binding:

```text
docs-writer-h2n4q   subject: docs-writer   policySets: [pypi-readonly]
pr-bot-8fj3d        subject: pr-bot        policySets: [github-agentydragon-agent]
researcher-4m9tz    subject: researcher    policySets: [github-agentydragon-agent, public-internet]
```

"Extra on top" is a longer set list, not a second mechanism:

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
    policySets: [github-agentydragon-agent, public-internet]
```

The specific, credentialed set is listed first. Why that order matters, and why it should not
have to, is the rest of this page.

## Rules are alternatives, and there is no exclusion

A rule carries hosts, methods, paths and an optional credential reference. There is no deny form and no way
to subtract a host from a broader pattern, which is what a `PolicySet` means by "Rules
are alternatives; a request matching any one of them is allowed."

So among the rules that match a request, **every one of them would allow it**. Walking bindings,
sets and rules in order and taking the first match does not decide allow versus deny; it
decides only which rule is named in the decision log and which credential, if any, is substituted.

The constraint that follows: where a broad set overlaps a credentialed one, the overlap cannot
be narrowed away, only ordered around.

## Opt-in public Internet access

`hosts: ["*"]` admits any destination host, subject to the existing public-address guard.
The generated `public-internet` set is available in both environments, but is absent from
all defaults, presets and standing bindings. An operator must grant it explicitly via a
`PolicyBinding`; merely creating the set grants nothing. No client is opted in automatically.

```yaml
apiVersion: agentplane.m.allegedly.works/v1alpha1
kind: PolicySet
metadata:
  name: public-internet
spec:
  forProvider:
    rules:
      - type: egress
        hosts: ["*"]
```

This is blanket **HTTP(S)** access, not raw TCP/UDP access. It deliberately permits public data
exfiltration and should not be granted to agents handling sensitive material without reviewing
that trade-off. Identity, binding revocation, method/path checks, TLS verification and
DNS/address pinning still apply. Private, loopback, link-local/metadata and other special-purpose
addresses remain blocked (production configures no address exemptions).

A blanket rule cannot set `credentialRef` or `clusterInternal` (admission and runtime validation).
Credential substitution and private backends need separate, destination-scoped rules. A known
credential placeholder presented to an unauthorized destination is refused even when a blanket
rule would otherwise admit the request. Existing placeholder-directed matching means the blanket
set cannot shadow an authorized credentialed rule, regardless of set/binding order.

For requests with no placeholder, the existing first-match ordering still selects the rule's
`clusterInternal` flag. Put explicit internal-host sets ahead of `public-internet` when
those routes are needed; blanket access alone never authorizes a private address.

## A broad set can break a credentialed one

Where the first matching rule decides, adding a broad set to a subject that already has a
credentialed one can stop the credentialed traffic instead of widening it.

Take `researcher` above with the list reversed, so a credential-less `public-internet` rule
(`hosts: ["*"]`) precedes `github-agentydragon-agent`. A request to `api.github.com` carrying
`Authorization: Bearer agentplane-credential-github-pat`:

1. `public-internet`'s rule matches first. It names no credential, so nothing is substituted.
2. The scan for presented credentials walks every `EgressCredential` in the namespace and finds
   `github-pat` presented at its `schemeToken` target, which no matching rule names.
3. The request is refused `403` with `x-agentplane-egress: denied; reason=placeholder-unresolved`.

Granting more would make GitHub start failing, which is what placeholder-directed matching below
forecloses.

Inside one binding the author chooses that order. Across bindings nobody does: the policy reader
index walks a subject's bindings in sorted binding-name order, so the **binding name** decides. A
seed named `all-sandboxes-open` is consulted before `researcher-4m9tz` and produces exactly the
refusal above; the same binding named `zz-open` is consulted after it and the request succeeds. The
alphabet is not a policy decision.

## Decided: placeholder-directed matching

The placeholder a request carries already says which credential the caller wants. The model takes
it as the selector:

- A request presenting a known placeholder is a request to use that credential. It is allowed if
  and only if some rule bound to the subject names **that credential** for that host, method and
  path, and that credential is what gets substituted.
- A request presenting no known placeholder falls back to the first bound rule that matches.

The scan for presented credentials walks every `EgressCredential` in the namespace rather than only
the bound ones, so a placeholder is a namespace-global credential identifier rather than a string
private to the rule that mentions it -- which is also why the placeholder is derived from the
credential's name instead of being written by hand.

What it buys:

- Allow versus deny becomes a union over the matching rules, which is what "rules are alternatives"
  already claims. A broad policy is then safely additive: it can widen a subject's reach and cannot
  take away a credentialed route.
- Cross-binding name order stops being observable, so there is nothing left to prioritise.
- Residual order — two rules naming the same credential, or two naming none — decides only which
  rule the decision log names.

### Rejected: a priority integer on the binding

Adding `PolicyBinding.spec.priority` and sorting bindings by it would remove the cross-binding
alphabet accident, and is the obvious reach once that accident is visible.

The constraint that killed it: ordering is not load-bearing for authorization. Ranking the inputs
enshrines a workaround for a semantic that can be fixed instead — once allow is a union over
matching rules there is no order left to rank. A priority also has to be set correctly at every
grant, including by the app's create form, which has no basis for choosing a number; an operator
picking policies is not choosing a precedence.

The field remains available later if a real case needs one. Nothing here depends on its absence.

### Rejected: a profile label selecting Sandboxes

A label stamped on each Sandbox at creation (`agentplane.allegedly.works/profile`) that a binding's
`sandboxSelector` matched gave "profile" a place to live without a new object.

The constraint that killed it: the concept then had no owning object, only a string two unrelated
places agreed on, and it bound a cross-cutting notion (Action approval, Kubernetes access and
other grants key off the same choice) into the egress resource, so the second consumer would extend
that resource or invent a parallel notion. A subject is one named object, never a selector; the
reusable bundle across rule types is a `PolicySet`, and a launch preset only names sets
([principles](principles.md#separate-concepts-mixed-and-matched-no-opaque-bundles)).

## A grant after launch is a new binding

Granting a set to an already-running sandbox creates a new binding naming just that sandbox,
rather than appending the set to a binding the sandbox already has.

`expiresAt` is per binding. A time-limited grant appended to a binding that also carries the
launch-time picks would put its expiry on all of them, so at the deadline the sandbox would lose
the sets it was created with. One binding per grant keeps each lifetime its own, and the union
over a subject's bindings composes them. Revocation follows the same seam: deleting one grant's
binding takes back that grant and nothing else.

The app's grant operation refuses a set name the catalog does not hold. A set deleted after the
grant can still leave a dangling name. PolicyService's binding diagnostics show the missing set
and the egress rules from valid sibling sets that still resolve. Use the proxy to confirm access
for an actual request.

## Where a binding came from, and what ends it

Two provenances, and the view distinguishes them by what is on the object rather than by anything
we stamp:

- A binding the app created at runtime carries an `ownerReference` to its one Sandbox, so deleting
  the sandbox garbage-collects the grant.
- A binding Flux applied carries Flux's inventory labels (`kustomize.toolkit.fluxcd.io/name`),
  which is what the view reads to say "from git" and what the app refuses to revoke: Flux prunes
  only what it applied and would re-create it on the next reconcile.

Who created a runtime binding is not re-asserted as a label of our own. Creating one is the whole
grant, so everyone who may create one is equally entitled, and the API server's audit log and
`managedFields` record the actor better than we could.

Owner references cascade on deletion, not on liveness. Nothing is owned by the app's Pod or its
Deployment, so the app going down revokes nothing — `expiresAt` is what fails closed, enforced by the
Policy Controller with no app in the loop.

### Rejected: the app renewing a grant like a lease

A short expiry the app extends while it still approves of the grant would give revocation a
heartbeat. It puts the app back into the enforcement path, which is the one property the split
between them exists to protect: with the app down, what a sandbox may reach does not change.

### Rejected: a per-request use counter

"Allow this one call" is the obvious reach once expiry exists, and a counter on the binding is the
obvious way to build it. A count of requests says nothing about what they did — a retry, a redirect
and a paginated read are one intention and three requests — so the counter would expire a grant
mid-operation and call it enforcement. A genuine one-shot needs something that can see the
operation, which is the webhook decision path a rule may later delegate to; nothing is built for it
until a rule needs one.

## Inference experiments

The `inference-experiments` set in staging grants direct Ollama
inference and LiteLLM's existing `cheap-experiments` key. It is separate from
`basic`, which contains Agentplane platform operations only. New sandbox launches
receive both through the deployment's default policies; standing caller bindings
and static OpenClaw explicitly include `inference-experiments`. Existing per-sandbox
bindings need an explicit grant update or a new sandbox; changing defaults does not
rewrite those grants. Run `agentplane egress rules` for the active
hosts, methods, paths, and credential placeholders; send the returned placeholder
as `Authorization: Bearer ...` through the configured proxy. Override any matching
`NO_PROXY` entry for these experiment calls (`curl --noproxy ''`), particularly
Static OpenClaw's direct LiteLLM conversation exception. The real tokens stay
in the isolated egress-credentials namespaces, not in agent sandboxes.

Ollama uses its authenticated listener at
`http://ollama.ollama.svc.cluster.local:11435`, including `/api/show`, `/api/chat`,
and the OpenAI-compatible inference endpoints. Model pull/create/delete is not
allowed. The GPUs are shared: keep probes bounded and avoid concurrent load tests.
LiteLLM is at `http://litellm.litellm.svc.cluster.local:4000`; its cheap-experiments
key retains the Terraform-managed model allowlist and shared spending budget.
Key-management and admin endpoints are not granted. This access is independent of
the workload-authenticated LLM ingress used for an agent's own conversation.
