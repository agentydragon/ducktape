# Egress credential protobuf schema spike

This package experiments with a protobuf-owned credential shape and Protovalidate rules. It is not
the PolicyService API and does not replace its validation. The test exercises required fields,
the source oneof, target field combinations and the restriction on Kubernetes account credentials.

The prototype is deliberately incomplete: the production parser also validates Kubernetes names,
Secret keys and HTTP header syntax. Its messages and protobuf field numbers are not a migration
contract. A production conversion needs to cover those rules, all create and update paths, and
compatibility with the existing PolicyService message and database records.

The provider currently embeds the Go credential spec in its managed resource and controller-gen
derives its CRD schema. The repository's existing `proto_openapi` produces an HTTP API document,
not a Kubernetes structural CRD schema; this spike does not provide a proto-to-Crossplane generator.
An explicit provider adapter remains an option. The provider's reconciliation test checks that a
service rejection reaches the managed resource's Synced condition, so rules need not all be
duplicated in Kubernetes admission.
