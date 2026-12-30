#!/usr/bin/env bash
# Schema-validate Kubernetes manifests: `kubeconform.sh FILE...`.
#
# Callers: the pre-commit hook, on changed hand-written files, and the render job
# (.github/workflows/render-manifests.yml), on every manifest of the rendered tree.
#
# CRD schemas from datreeio/CRDs-catalog cover Flux, cert-manager, external-secrets, etc.;
# schemas/ holds schemas the catalog lacks or gets wrong (schemas/BUILD.bazel says where each
# comes from). Kinds with no schema in either place are skipped (`-ignore-missing-schemas`).
set -euo pipefail

schemas="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/schemas"

# Not Kubernetes resources:
# - kustomize config files (kustomize.config.k8s.io/v1beta1)
# - Authentik blueprints
# - Authelia configuration consumed via configMapGenerator
# - parked GitHub Actions workflows
# - a partial HelmRelease the tofu-controller image-pins Component patches in
excluded='(^|/)cluster/((k8s|generated|parked)/.*/kustomization\.yaml|k8s/authentik/app/blueprints/.*|parked/authelia/(configuration|users)\.yml|parked/public-coder-agent/ci/.*|k8s/tofu-controller-image-pins/helmrelease-image\.yaml)$'

files=()
for file in "$@"; do
  [[ $file =~ $excluded ]] || files+=("$file")
done
((${#files[@]})) || exit 0

# TODO: Derive Seaweed's schema from the pinned operator CRD and remove its GVK skip; the
# public catalog schema predates master.persistence.
# -skip is a comma-separated string; repeated flags keep only the last value.
exec kubeconform \
  -schema-location default \
  -schema-location "$schemas/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json" \
  -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
  -ignore-missing-schemas \
  -skip 'seaweed.seaweedfs.com/v1/Seaweed,agentplane.allegedly.works/v1alpha1/PolicySet,agentplane.allegedly.works/v1alpha1/PolicyBinding,agentplane.allegedly.works/v1alpha1/EgressCredential' \
  "${files[@]}"
