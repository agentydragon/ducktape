# External credential distribution

This is the cluster-wide pattern for static credentials used by services outside
the cluster. It began with LLM provider keys and also applies to other eligible
API credentials. The canonical SOPS Secret manifests and generated grants are
kept in this directory and assembled by the `external-creds` Kustomization. Every source Secret lives in `ducktape-flux`, the only namespace
the shared `ClusterSecretStore` reads.

## Ownership and authorization flow

- The supplier owns the canonical Secret, an exact-name `get`-only Role, and a
  RoleBinding for each approved consumer ServiceAccount. These are reconciled
  by the `external-creds` Kustomization; generated grants are collected in
  `external-creds.k8s.yaml`. The explicit authorization roster is
  [`app.py`](app.py). Regenerate
  manifests with `bb run //cluster/cdk8s:generate_manifests`.
- `external-secrets-config` owns the shared `ClusterSecretStore`. Referent
  authentication resolves its `external-creds-reader` ServiceAccount in the
  consuming ExternalSecret's namespace; the store omits the ServiceAccount
  `namespace` field.
- The consumer owns its `external-creds-reader` ServiceAccount and
  ExternalSecret.
- The consumer Flux Kustomization depends on `external-secrets-operator`, which
  serves the ExternalSecret CRD and ESO's admission webhook, and on neither
  `external-secrets-config` nor `external-creds`: its ExternalSecret retries
  until the store, the source Secret and its RoleBinding exist. Static suppliers
  do not depend on ESO or consumer namespaces: a RoleBinding may name a
  ServiceAccount before that namespace or identity exists.

Approval stays at the source. Referencing the shared ClusterSecretStore does
not grant access: the Kubernetes provider cannot read a canonical Secret
unless `external-creds` contains a RoleBinding for that namespace's
`external-creds-reader` ServiceAccount. As defense in depth, the store's namespace
conditions are derived from the approved namespaces in `CREDENTIALS`. The approved namespace remains the
trust boundary: workloads or operators able to use its approved identity can
receive the credential.

## Adding a credential or consumer

Add a static credential by creating one encrypted source Secret under
`cluster/cdk8s/external_creds` and adding its non-secret metadata to `CREDENTIALS`
in `app.py`. Add a consumer by adding its explicit
`ApprovedConsumer` entry there, then add the ServiceAccount and ExternalSecret.
A namespace needs only one
`external-creds-reader` ServiceAccount even when it receives multiple approved
credentials.

The PostScan Mail key is an exception: its original encrypted Secret and namespace
are kept unchanged so SOPS can verify the existing MAC. Agentplane copies the
single key through a dedicated, scoped SecretStore; it is not in the shared store.

`dreo-account.sops.yaml` (for [future Home Assistant provisioning](../../../homeassistant/TODO.md))
and `openclaw-telegram-bot-token.sops.yaml` (kept by owner decision after its
consumers retired) are stored only; nothing publishes or applies them.

## Moving existing resources

Follow the [staged migration procedure](../../AGENTS.md#migrating-stateful-flux-kustomizations)
and the [cdk8s ownership settings](../AGENTS.md#kustomization-ownership-changes).

## Scope

This pattern excludes cluster-internal credentials, Kubernetes-native identity
and PKI material, and credentials minted or rotated by a controller. OAuth and
session credentials (for example Tana and CLIProxyAPI) remain explicit
exceptions. Normal workloads use scoped LiteLLM virtual keys instead of vendor
credentials where that is available.
