# Central GitHub API observation proxy · parked

[Revival steps](../README.md) · [chart](../../../../cluster/cdk8s/x/github_api_proxy/proxy.py)
· [runtime](../central/README.md) · [host relay](../../github_api_capture/README.md#client-transport)

[App inputs](app/kustomization.yaml) alone cannot deploy. Regenerate the chart
and image pin, restore the Flux wiring and supply fresh Secrets. The proxy also
sees cloud-mediated GitHub work on Claude endpoints. Keep its credentials,
interception CA and network policy separate from the agent-sandbox proxy.

## Transport and identity

- Dedicated TLS passthrough on `github-proxy.allegedly.works:8443`. Verify
  listener **and** TLSRoute conditions, then authenticated CONNECT. Shared 443
  listeners [conflicted despite a programmed Gateway](../debug/github_graphql_exhaustion/central_proxy_migration.md#route-checks).
- Verify outer TLS with a publicly trusted endpoint certificate. Keep the
  inner signing key in-cluster. Pin only the verified public interception CA
  in app-private trust.
- One SOPS Secret per client, decrypted only by Flux and the corresponding
  host. Supply `app/{wyrm2,rugged}-credentials.sops.yaml` for the template.
  Use the [relay format](../../github_api_capture/README.md#authenticated-relay).
  Client IDs identify shared credentials. CLI and Desktop can use the same one.
- Route only the TLS proxy publicly. Restrict egress to DNS and public HTTP(S),
  excluding cluster nodes even for public names. Keep runtime destination
  checks and DNS pinning. Network policy alone cannot fence Pod loopback.

## Deployment checks

1. Verify registry credentials, issuer substitution, monitoring CRDs, Secret
   delivery, reconciled revision and running digest. Test both trust chains.
   Wrong or missing credentials, bad TLS and unreachable parents must fail closed.
2. Run one `Recreate` writer on the chart's 20 GiB replicated RWO PVC.
   Keep the claim excluded from pruning. The launcher needs writable storage.
   Keep signing PEMs in memory, separate from captures. No privilege escalation,
   capabilities or ServiceAccount token.
3. Check real Desktop activity, OAuth callbacks, ordinary requests and the
   configured exact-route block per host. Verify client metrics and incremental
   stream metadata. Test restart after Secret rotation or certificate renewal.
   Private captures must append without retaining proxy passwords.
4. Verify PodMonitor scrapes independently of Service readiness, capture-failure
   and missing-target alerts, kubelet volume statistics and notification delivery.
   Capture loss leaves the proxy ready. Inspect incomplete flows before restart.
   No automatic rotation or deletion. Arrange retention before unattended use.

[Quota observations](../debug/github_graphql_exhaustion/README.md) need independent
account evidence.
