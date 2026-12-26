# Credential destination transport

[Operator decision](../../plans/task_dag.md#egress_credential_transport_design--credential-upstream-schemes-and-ports)
for ordinary HTTP rules that substitute an `EgressCredential`. The [matcher](../internal/policy/evaluate.go)
allows substitution on a matching host even over plaintext or a different port.
Keep the stricter checks for [Git and GitHub endpoints](../README.md#experimental-git-and-github-routes),
the Kubernetes API and [PostgreSQL](../SPEC.md#postgresql). First-party [SVID routes](gateway.md#where-should-first-party-routes-terminate)
use a separate trust path.

## Alternatives and recommendation

Prefer explicit **(scheme, port) pairs per grant**. Independent lists would allow their
cross-product. Grant changes and revocation follow the existing watch. The alternative,
a deployment allowlist for plaintext exceptions to mandatory TLS, splits authority across
two configurations and may require a proxy rollout per change.

`clusterInternal` permits private DNS answers. It cannot authorize plaintext by itself.
Keep host, path, method, Identity and credential UID restrictions. Verify TLS to the
actual upstream. Public gateway TLS makes no promise about the next hop.

## Source inventory

Before approval, inspect rendered testing and staging PolicySets and their bindings,
including delivery and public coders. Compare [common grants](../../../cluster/cdk8s/agentplane/egress.py),
[staging credentials](../../../cluster/cdk8s/agentplane/egress_staging_credentials.py)
and [Action policies](../../../cluster/cdk8s/agentplane/actions_staging_policies.py).
Review each ordinary grant, even when the same credential has a narrower protocol rule.

- Propose HTTPS 443 for public destinations including GitHub, GitLab, BuildBuddy,
  Google, Grocy, ActivityWatch, the public quota and spend APIs, mailbox and PostScan Mail.
  Grant any other HTTPS port explicitly.
- Review HTTP only for exact internal hosts with `clusterInternal: true`. Check
  [LiteLLM](../../../cluster/cdk8s/litellm/endpoint.py) on 4000 for both experiment and
  all-model grants, [Home Assistant](../../../cluster/cdk8s/home_assistant/app.py) on 8123,
  [dashboard quota](../../../cluster/cdk8s/dashboard/endpoint.py) on 8080 and
  [ClickHouse history](../../../cluster/cdk8s/clickhouse/client.py) on 8123.
  Verify the credential, scheme and port in each deployment before allowing an exception.

## Enforcement and implementation acceptance

If the operator selects rule-local grants, check the following before rollout.

- Require explicit origin pairs on credential-bearing rules; omission must not retain unrestricted
  substitution. Credentialless rules retain their current HTTP(S) behavior. A credentialless
  grant must never rescue a refused placeholder-bearing request.
- Decide CONNECT using its actual host and port, then decide every inner request using its own
  admitted authority, normalized scheme and effective port. CONNECT permission is not permission
  to substitute. Derive scheme from the proxy's transport handling, never a forwarded header.
  HTTP/2 versus HTTP/1.1 does not change the origin contract; a WebSocket upgrade is subject to
  the same admission before switching protocols.
- Check transport permission before returning credential material or opening the upstream
  connection, and include it in the existing policy recheck after DNS I/O. Preserve verified TLS,
  pinned-address dialing, private-address checks, and per-request identity/revocation semantics.
- Update the [Rule schema](../../policy/api/resourcev1/policy_types.proto), policy readers,
  Crossplane provider and generated CRDs, cdk8s and other callers together. Derive grants
  from Service or origin definitions. Publish the selected contract in [the spec](../SPEC.md).
- Use the existing real-binary tests for a permitted TLS rewrite, refused public plaintext with
  zero upstream accepts, an explicit internal h2c rewrite, refusal on another port, and watch
  revocation. Keep the existing streaming suite; no separate protocol-by-credential matrix.

Before rollout, check generated grants and existing bindings. Confirm that every serving
replica runs the enforcing reader and has received those grants. Publishing a new field
cannot enforce it on old proxies. Reserve live checks for specific rollout uncertainties.
