# LiteLLM TODO

## Reconcile changes to client key Secrets

Changing a client key's SOPS value updates the Kubernetes Secret but does not rotate
the existing LiteLLM key. On December 5, 2026, a disposable key remained Ready and
Synced after its Secret changed and a subsequent forced reconciliation; the new key
received HTTP 401. The old key remained the managed identity. A `keyWoVersion` bump
requests replacement, which Upjet blocks for an existing managed resource.

Implement a declarative rotation path that detects changes without a manual version
bump, preserves the key's model policy, coordinates client rollout and old-key
retirement, and survives retries and controller restarts without leaking credentials.
Do not report the resource as successfully converged while the Secret and managed
key differ. Verify rotation and unchanged-secret reconciliation with a disposable
key and real requests, including failure recovery.

LiteLLM v1.103.0 has [`/key/regenerate` with a caller-selected `new_key`](https://github.com/BerriAI/litellm/blob/v1.103.0/litellm/proxy/management_endpoints/key_management_endpoints.py),
but virtual-key regeneration is gated on an Enterprise license. Evaluate an
available alternative rather than assuming that endpoint is usable.
