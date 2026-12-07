# Agentplane service and Crossplane schemas: problem and options

Status: open design question. This document records constraints and alternatives; it does not select a source of truth
or authorize a migration. The [EgressCredential spike](https://github.com/agentydragon/ducktape/pull/22637) explored a
protobuf-first path and exposed costs that need a separate design decision.

## Problem

Several Agentplane concepts have a service representation and a Kubernetes or Crossplane representation. Their
fields, validation, generated clients, storage and reconciliation must agree, but their definitions and conversion paths
do not all have the same authority or generation direction. Kubernetes-style types do not imply that Kubernetes is the
authoritative store for the corresponding service record.

Examples on `devel`:

- `EgressCredential` has a hand-written [PolicyService proto](../policy/v1/policy_service.proto), a separate
  [Kubernetes-shaped Go spec](../egress/api/v1alpha1/types.go), proxy-specific presentation types and validation, and a
  separate [rules API target](../egress/api/rules/egress_rules.proto). PolicyService owns the record; the proxy reads it
  from the service. A Secret reference names a Kubernetes Secret and key, not the Secret value.
- Policy sets, bindings, managed service accounts, service account grants and Kubernetes role sets have
  [Go API types](../policy/api/v1alpha1/types.go). A [generator](../policy/api/v1alpha1/protogen/main.go) derives the
  policy resource proto from those types; PolicyService and the provider translate representations through JSON. The
  service owns policy records; Kubernetes account resources are reconciled separately.
- EnvironmentService represents a [template spec](../environments/v1/environment_service.proto) as `google.protobuf.Struct`,
  while the [Sandbox template Go types](../sandboxes/api/types.go) and their validators describe its contents. The
  Crossplane provider submits templates to EnvironmentService, whose record store holds the templates.

- Crossplane [Identity parameters](../../cluster/providers/agentplane/apis/v1alpha1/identity_types.go) and
  [standing workload registration parameters](../../cluster/providers/agentplane/apis/v1alpha1/workload_registration_types.go)
  map selected fields into PolicyService requests. Review their field ownership and validations too, while preserving
  any intended differences between declarations and RPC operations.
- Environment creation requests and configuration views also overlap with [SandboxSpec](../sandboxes/api/types.go). They
  have different purposes and are not necessarily the same contract, but shared fields and their validation need an
  explicit ownership and mapping decision.

These are candidates for a common approach, not a claim that every Agentplane protobuf or Kubernetes type should have
the same representation. TODOs at the affected definitions and conversion points link back here for review when that
approach is selected.

## Constraints and wishes

- Services speak gRPC and need well-defined request and response types; Go service code must validate writes. Generated
  JavaScript/TypeScript clients are also consumers. Client generation and existing field names and wire semantics matter.
- Crossplane must be able to declare and reconcile these resources. Kubernetes needs a structural schema for admission,
  pruning and user-facing documentation; provider status should explain service validation failures.
- Prefer one authoring source for each type and each rule, with an explicit generation chain. Generated artifacts must be
  reproducible and fail visibly when a source construct is unsupported. Avoid hand-maintained parallel field lists,
  repetitive conversions and unnecessary serialize-then-parse round trips between equivalent in-memory types.
- Ideally simple constraints and useful validation are available to Crossplane/Kubernetes as well as the service. It is
  acceptable for the service alone to reject some combinations, provided failures surface clearly to the caller. Do not
  assume that JSON Schema, Kubernetes CEL and protobuf validation have identical semantics.
- Storage is an implementation choice of the owning service and may evolve independently of the public contract.
  Separate an object that names a Secret from the actual Secret material; choose API visibility intentionally.
- Account for field presence, defaults, JSON and protobuf names, enums and oneofs, unknown fields, byte versus character
  lengths, Kubernetes pruning, and validation timing. Schema changes and storage changes need the applicable Agentplane
  staging and rollout policy; compatibility shims are not automatically required. Incompatible wire changes can be
  tracked for later when they are outside the chosen slice.

## Design choices to evaluate

1. **Protobuf-first.** Author service types and portable validation in `.proto`; generate service/client bindings and a
   Kubernetes/Crossplane schema from it. Decide whether the provider can consume the protobuf message directly at the
   Kubernetes boundary, or needs a generated Kubernetes Go type and a generated typed converter. Standard Go protobuf
   oneofs and `protojson` do not automatically behave like controller-gen's ordinary Go JSON structs. Establish how
   Protovalidate annotations and cross-field rules map to Kubernetes; do not silently present partial validation as full.
2. **Go/Kubebuilder-first.** Author Go types and Kubernetes markers; generate CRDs and protobuf messages, as part of the
   policy API already does. Determine how to represent protobuf field numbers, oneofs, client-facing semantics and
   validations without depending on Go or Kubernetes conventions in every consumer.
3. **A schema-first intermediate.** Author a language-neutral schema and generate both protobuf and Kubernetes schemas,
   client code and service validators. Establish which schema can express gRPC wire compatibility, Kubernetes structural
   schemas and the needed validation, and whether the generators are maintained and usable in our Bazel builds.
4. **Separate contracts with explicit mappings.** Maintain service and Kubernetes types independently and convert between
   them, with tests for drift. This gives each API an independent shape but repeats fields and may require separate rules;
   generated typed mappings are an alternative to JSON round trips.

Existing tools are not interchangeable. `controller-gen` and Crossplane `angryjet` start from Go types; they generate
CRD and Crossplane support, not a gRPC provider. [Upjet](https://github.com/crossplane/upjet) generates a provider from a
Terraform provider. Third-party [protoc-gen-crd](https://github.com/yandex/protoc-gen-crd) generates CRD YAML from
annotated proto, but is not a Crossplane reconciler and documents limitations around protobuf `oneof` validation. Evaluate
actual tooling and maintenance, rather than assuming protobuf, OpenAPI or Terraform automatically solves the full chain.

## Questions and evidence for a decision

- Which source should own field shapes, public descriptions and validations? Which rules must be authored separately
  because a target cannot express them? How are unsupported or changed rules detected?
- Can a provider accept Kubernetes JSON once and use the service protobuf directly, including oneofs and unknown fields,
  while still satisfying Crossplane's managed-resource interfaces? If not, what generated typed bridge is necessary?
  Some Kubernetes JSON decoding is intrinsic to the API boundary; converting an already-decoded Go structure to JSON
  merely to decode an equivalent protobuf is a separate cost.
- Can generated Kubernetes schemas preserve simple constraints and useful descriptions? Which combinations are rejected
  at admission, and which only at service validation? Are errors actionable in Crossplane status and direct clients?
- What does each approach do to existing consumers, wire compatibility, persisted data, staged rollout and rollback?
  Do not confuse the separate issue of which metadata is exposed with whether a reference contains a secret value.
- Compare generator/runtime dependencies, number of authored definitions, lines and kinds of generated code, conversion
  paths, test coverage and maintenance cost. Test a representative credential end to end: Kubernetes admission,
  provider reconciliation, gRPC validation and service storage, plus generated JavaScript/TypeScript use.
