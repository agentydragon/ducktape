# Typed private-network targets

Replace the `cluster_internal` flag on egress rules with the networks the rule's hosts resolve into.
Chosen 2027-01-01 over in-cluster Service targets, keeping the flag, and dropping the check.

## Why

- `cluster_internal` on `HttpAccess` and `PostgresRule` (`policy/api/policy_types.proto`) lifts the
  private-address refusal for the deciding rule: any RFC 1918 or ULA address passes
  (`internal/upstream/classify.go` `Reachable`). Loopback and link-local stay refused.
- This check is the only per-Identity guard on in-cluster destinations. Cilium fences the shared
  proxy Pod by the union of every Identity's destinations (`cluster/cdk8s/agentplane/egress.py`
  `_add_network_policy`). So the flag grants "any private address the proxy Pod reaches" for the
  rule's names, as far as DNS points them.
- A CIDR list names no Kubernetes concept, so it works in an installation without Kubernetes
  ([principles](../../docs/principles.md)).

## Shape

- `repeated string private_networks = 6` on `HttpAccess` and `PostgresRule`, mirrored on
  `egress_rules.proto` `PostgresRule`. Protovalidate: `ip_prefix`, at most 8.
- Set: every address the host resolves to must lie in one of the networks. An answer outside them,
  public included, refuses the host whole, as the refusal does today. Unset: public addresses only,
  as today.
- Parsing refuses:
  - a prefix with host bits set (`10.96.0.1/12`);
  - a prefix overlapping loopback or link-local (`127.0.0.0/8`, `::1/128`, `169.254.0.0/16`,
    `fe80::/10`);
  - a prefix reaching outside RFC 1918 and ULA space (`netip.Addr.IsPrivate`, what the flag lifts
    today);
  - networks on a blanket `*` rule, as `clusterInternal` is refused there now.
- The pin cache is keyed by host and port, so `held` and `AllowsPin` recheck a held address against
  the deciding rule's networks, as they recheck the flag now.
- The PolicySet dialog shows a rule's networks as one quiet line (`frontend/policy/rule_renderer.tsx`).
  `agentplane egress` text (`cli/egress_text.go`) prints them for PostgreSQL rules.

## Staging

- 13 rules in 10 sets set the flag, all for `*.svc.cluster.local` Services: Alertmanager, Mimir,
  SeaweedFS (2), Home Assistant, the aiquota dashboard and ClickHouse, the Plaid PostgreSQL database,
  and the API server for the 5 `k8s-account-*` sets. cdk8s declares them in
  `cluster/cdk8s/agentplane/{actions_staging_policies,egress_staging_credentials,egress}.py`, and
  `crossplane-provider-agentplane` writes them to PolicyService
  (`cluster/providers/agentplane/apis/v1alpha1/policy_{grant,rule}_types.go`).
- They resolve to ClusterIPs in the Service network: Talos' default `10.96.0.0/12`, which the repo
  never sets. Declare it once in cdk8s. Before step 2, confirm it with the `kubernetes` Service's
  ClusterIP, and resolve each of the 13 hosts from a running Environment bound to your Identity
  with `processes__StartProcess`. A headless Service would resolve
  into the Pod network (`10.244.0.0/16`) instead.
- Test fixtures set the flag too: `agentplane/system_tests/deployment/fixture_chart.py` and the
  `egress_platform` scenario.

## Steps

Each is one PR, live before the next one merges.

1. **Readers.** Add the proto fields, parsing and the proxy check. `cluster_internal` keeps its
   meaning while both exist, and a rule setting both is refused. The provider's types and CRD gain
   `privateNetworks`. The gate resolves before it picks a rule ([rule choice](#rule-choice)). Update
   the dialog, the CLI and the system-test fixtures. Go tests cover answers
   inside, outside, public and mixed, and each parse refusal. Images of the proxy, PolicyService and
   the provider must be live before step 2.
2. **Staging rules.** cdk8s moves the 13 rules to `private_networks=[SERVICE_NETWORK]`, and the
   manifests regenerate. Rollback: revert this PR; the flag still works. Once Flux applies it, the
   decision log (`egress_admin` `ListDecisions`) shows the 13 hosts admitted and no
   `address-forbidden` refusals for them.
3. **Remove the flag.** Reserve field 5 and its name in both protos, and delete the provider field,
   `Rule.ClusterInternal`, its tests and its docs (`egress/{SPEC,README}.md`,
   `egress/docs/egress_composition.md`, `egress/config.proto` `upstream_ca_file`). TLS passthrough
   CONNECTs (`internal/proxy/passthrough.go`) pass `true` today. They take the RFC 1918 and ULA
   networks as a constant, since their targets are Agentplane's own in-cluster Services. Before
   merging, check that no PolicyService row still sets the flag.

## Rule choice

Decided 2027-01-01: pick the rule by the resolved addresses. Today, a request without a known
placeholder goes to the first matching rule, and that rule's flag drives the pin, which is why
[egress composition](../docs/egress_composition.md) says to put internal routes ahead of
`public-internet`. Step 1 resolves the host first, then takes the first matching rule whose networks
admit every answer, so order stops mattering. A request presenting a credential still goes only to
the rule naming that credential. Step 3 deletes the ordering advice.

## Unchanged

- `exempt_networks` stays the operator's setting; staging exempts none.
- Loopback and link-local stay unreachable through any rule.
- The Cilium policy on the proxy Pod stays, bounding the union.
