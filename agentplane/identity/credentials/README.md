# Workload identity

Issues and resolves the SVIDs Agentplane workloads present
([workload authentication](../../docs/workload_authentication.md#workload-registrations)).

- `registration`: the workload registration PolicyService stores. Its holder writes the subject and
  binding; only the issuer writes `Status`. Its required subject is an Identity in the verifier's
  policy namespace, pinned by the Identity's exact UID; a record's subject changes only together
  with a new binding.
- `workloadid`: the canonical SPIFFE URI codec for a workload's namespace, name and credential ID.
- `issuer`: the reconciler the Policy Controller hosts
  ([its contract](../../policy/SPEC.md#workload-credentials)).
- `requester`: how a Go owner asks for a credential (`Requester.Ensure`, `Requester.Revoke`). It
  tells its record from another's by the holder: an Environment, an Action box by its caller, or a
  standing workload by its declaration; it never adopts another's. It reads records uncached, and
  reports a credential only once `Status.ObservedGeneration` has caught up with what it wrote.
- `resolver`: how a verifier turns a verified leaf into its subject
  ([the steps](../../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)).
