# External credential source manifests

The encrypted canonical Secret manifests live here and remain hand-written.
cdk8s generates the reader Roles, RoleBindings, and Flux/Kustomize wiring.
See [external credential distribution](../../cdk8s/external_creds.md) for the
ownership model, authorization roster, trust boundary, and maintenance workflow.

The PostScan Mail key is an exception: its original encrypted Secret and namespace
are restored unchanged so SOPS can verify the existing MAC. Agentplane copies the
single key through a dedicated, scoped SecretStore; it is not in the shared store.
