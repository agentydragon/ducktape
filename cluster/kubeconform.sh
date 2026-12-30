#!/usr/bin/env bash
# Schema-validate Kubernetes manifests: `kubeconform.sh FILE...`.
#
# Callers: the pre-commit hook, on changed hand-written files (its `exclude` lists the YAML
# there that is not a Kubernetes resource), and the render job
# (.github/workflows/render-manifests.yml), on the generator's output in the rendered tree.
#
# CRD schemas from datreeio/CRDs-catalog cover Flux, cert-manager, external-secrets, etc.;
# schemas/ holds schemas the catalog lacks or gets wrong (schemas/BUILD.bazel says where each
# comes from). Kinds with no schema in either place are skipped (`-ignore-missing-schemas`).
set -euo pipefail

schemas="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/schemas"

# TODO: Derive Seaweed's schema from the pinned operator CRD and remove its GVK skip; the
# public catalog schema predates master.persistence.
# -skip is a comma-separated string; repeated flags keep only the last value.
exec kubeconform \
  -schema-location default \
  -schema-location "$schemas/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json" \
  -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
  -ignore-missing-schemas \
  -skip 'seaweed.seaweedfs.com/v1/Seaweed,agentplane.allegedly.works/v1alpha1/PolicySet,agentplane.allegedly.works/v1alpha1/PolicyBinding,agentplane.allegedly.works/v1alpha1/EgressCredential' \
  "$@"
