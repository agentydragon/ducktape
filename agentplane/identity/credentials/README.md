# Workload identity

Issues and resolves the SVIDs Agentplane workloads present
([workload authentication](../../docs/workload_authentication.md#workload-registrations)).

- `api/v1alpha1`: the `WorkloadCredential` shape PolicyService stores each workload registration in.
  Its owner writes `spec`; only the issuer writes `status`. Its required subject is an Identity in
  the verifier's policy namespace, pinned by the Identity's exact UID; a record's subject changes
  only together with a new binding.
- `workloadid`: the canonical SPIFFE URI codec for a workload's namespace, name and credential ID.
- `issuer`: the reconciler the Policy Controller hosts
  ([its contract](../../policy_controller/SPEC.md#workload-credentials)).
- `requester`: how a Go owner asks for a credential (`Requester.Ensure`, `Requester.Revoke`). It
  tells its record from another's by the Sandbox labels it writes, or, for a record nothing owns
  (an Identity's Action box), by other labels it writes and checks; it never adopts another's. It reads
  records uncached, and reports a credential only once `status.observedGeneration` has caught
  up with the spec it wrote.
- `resolver`: how a verifier turns a verified leaf into its subject
  ([the steps](../../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)).
