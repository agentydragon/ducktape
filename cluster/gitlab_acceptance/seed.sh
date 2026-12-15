#!/usr/bin/env bash
# Seed the production acceptance project through the operator's managed SSH identity.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
seed="$fixture/../generated/gitlab/demo-seed"
scratch_root="${TMPDIR:-/tmp}/agents/$(date -u +%Y_%m_%d)/gitlab-acceptance"
mkdir -p "$scratch_root"
work=$(mktemp -d "$scratch_root/seed.XXXXXX")
trap 'rm -rf "$work"' EXIT
git clone --quiet --branch main ssh://git@gitlab.allegedly.works:2223/platform/acceptance.git "$work/project"
cp "$fixture"/{.gitlab-ci.yml,go.mod,main.go,main_test.go} "$work/project/"
mkdir -p "$work/project/k8s/image-pins"
cp "$seed"/{demo-seed.k8s.yaml,kustomization.yaml} "$work/project/k8s/"
# Flux owns the selected tag after the first successful build.
if [[ ! -f "$work/project/k8s/image-pins/kustomization.yaml" ]]; then
  cp "$fixture/image-pins/kustomization.yaml" "$work/project/k8s/image-pins/"
fi
git -C "$work/project" add -- .gitlab-ci.yml go.mod main.go main_test.go k8s
if ! git -C "$work/project" diff --cached --quiet; then
  git -C "$work/project" commit -m 'Seed GitLab delivery acceptance project'
  git -C "$work/project" push origin HEAD:main
fi
