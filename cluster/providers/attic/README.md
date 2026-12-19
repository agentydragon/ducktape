# Attic Crossplane provider

Manages [Attic](https://github.com/zhaofengli/attic) Nix binary caches through the server's `/_api/v1/cache-config/{name}` API. It uses Crossplane's managed reconciler, controller-runtime, controller-gen and angryjet; Bazel generates DeepCopy methods, Crossplane interface methods and CRDs, and none of that is checked in. The image holds the controller and its Crossplane package metadata. The API types, registration and ProviderConfig controller are adapted from the [Crossplane provider template](https://github.com/crossplane/provider-template/tree/d3efb9cfe9c1a61903d2ac2c5b402258e7e4d55b), licensed under [Apache 2.0](LICENSE-APACHE-2.0).

API group `attic.m.allegedly.works/v1alpha1`: namespaced `Cache`, `ProviderConfig`, `ProviderConfigUsage`, and cluster-scoped `ClusterProviderConfig`.

## Authentication

Attic accepts HS256 JWTs signed with the server secret. `ProviderConfig.spec.credentials` is a Secret key holding that secret as base64, the same text the server reads from `ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64`. The Secret must be in the managed resource's namespace. `spec.serverURL` is the server's base URL.

Every API call mints its own token: valid 5 minutes, `nbf` 60 s in the past, `sub` `attic-provider`, no issuer or audience. It grants only the call's permission on the one cache:

| Call             | Bits | Server check                                              |
| ---------------- | ---- | --------------------------------------------------------- |
| `GET` (observe)  | `r`  | `require_pull`                                            |
| `POST` (create)  | `cc` | `require_create_cache`                                    |
| `PATCH` (update) | `cr` | `require_configure_cache`; retention (`cq`) is never sent |
| `DELETE`         | `cd` | `require_destroy_cache`                                   |

Tokens are never stored or logged.

## `Cache`

The cache name is `crossplane.io/external-name`, which defaults to the object name; it must match the server's rule (`[A-Za-z0-9][A-Za-z0-9_+-]{0,49}`).

| Field                   | Mutable | Meaning                                                                                                                                              |
| ----------------------- | ------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `isPublic`              | yes     | anonymous pull                                                                                                                                       |
| `priority`              | yes     | substituter priority, lower wins                                                                                                                     |
| `upstreamCacheKeyNames` | yes     | compared as a set; reconciled on existing caches                                                                                                     |
| `storeDir`              | no      | CRD rejects edits; remote drift is an `ImmutableDriftError`, never rewritten                                                                         |
| `keypairSecretRef`      | no      | key in a same-namespace Secret holding a `nix key generate-secret` string; sent verbatim on creation only. Without it the server generates a keypair |

`status.atProvider` has `publicKey`, `substituterEndpoint` and `apiEndpoint`. Retention is not managed: the server default applies.

The server never returns the private key, so a keypair differing from `keypairSecretRef` is not detected, and the reference is not read after creation.

## Deleting

Deleting a cache on the server destroys its stored objects. A `Cache` removes the remote cache on deletion only when its `managementPolicies` include `Delete`. The deployment sets `ALLOW_REMOTE_DELETE` (required, `true` or `false`); when `false`, Delete fails with `ErrRemoteDeleteDisabled` whatever the policies say, and the resource stays until the policy drops `Delete`. Observe, Create and Update never delete, so a `Cache` with `["Observe", "Create", "Update"]` is safe to remove from Kubernetes. Use `Observe` alone to watch a cache without changing it.

## Compatibility

Responses are decoded tolerantly: the provider reads only the fields above and ignores others. The server's source was read at Attic's `main` branch; a deployed older image may differ.
