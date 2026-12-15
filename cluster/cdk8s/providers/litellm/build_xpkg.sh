#!/usr/bin/env bash
# Build and optionally publish the LiteLLM Crossplane package from a pinned
# adapter commit and Go toolchain. Both are included in the package tag.
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 ]]; then
  echo "usage: $0 OUTPUT_DIR [--push]" >&2
  exit 2
fi

OUTPUT_DIR="$1"
MODE="${2:-build}"
case "$MODE" in
  build | --push) ;;
  *)
    echo "expected --push or no mode, got: $MODE" >&2
    exit 2
    ;;
esac

ADAPTER_REPO="https://github.com/agentydragon/provider-litellm.git"
ADAPTER_BRANCH="codex/known-null-key-organization-id"
RELEASE="$(dirname "${BASH_SOURCE[0]}")/release.py"
ADAPTER_REV="$(python3 "$RELEASE" adapter_revision)"
GO_VERSION="$(python3 "$RELEASE" go_version)"
PACKAGE_VERSION="$(python3 "$RELEASE" package_tag)"
PUBLISH_REGISTRY="$(python3 "$RELEASE" package_registry)"

# Use the exact same compiler for the adapter and Terraform provider builds.
export GOTOOLCHAIN=local
actual_go_version="$(go env GOVERSION)"
if [[ "$actual_go_version" != "go$GO_VERSION" ]]; then
  echo "expected Go $GO_VERSION, found $actual_go_version" >&2
  exit 1
fi
BUILD_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/ducktape-litellm-xpkg.XXXXXXXX")"
trap 'rm -rf -- "$BUILD_ROOT"' EXIT

mkdir -p "$OUTPUT_DIR"
git clone \
  --quiet --filter=blob:none --no-checkout --branch "$ADAPTER_BRANCH" \
  "$ADAPTER_REPO" "$BUILD_ROOT/provider"
git -C "$BUILD_ROOT/provider" checkout --quiet --detach "$ADAPTER_REV"
git -C "$BUILD_ROOT/provider" submodule update --init --recursive --quiet

PROVIDER_SRC="$BUILD_ROOT/work/tf-provider-src"
PROVIDER_MIRROR="$BUILD_ROOT/work/tf-mirror"
MAKE_ARGS=(
  "VERSION=${PACKAGE_VERSION}"
  "HOSTARCH=amd64"
  "PLATFORMS=linux_amd64"
  "TERRAFORM_PROVIDER_SRC=${PROVIDER_SRC}"
  "TERRAFORM_PROVIDER_MIRROR=${PROVIDER_MIRROR}"
)

make -C "$BUILD_ROOT/provider" "${MAKE_ARGS[@]}" terraform-provider
(cd "$PROVIDER_SRC" && go test ./internal/provider -run '^(TestReadKeyClearsOrganizationIDWhenAPIOmitsIt|TestKeyWriteOnlyCrossplane(Create|Update)RetainsPlannedValueProtocol)$' -count=1)
# This adapter's xpkg.build target builds the runtime image but does not build
# the Crossplane provider binary that the image Makefile stages into its context.
make -C "$BUILD_ROOT/provider" "${MAKE_ARGS[@]}" go.build
make -C "$BUILD_ROOT/provider" "${MAKE_ARGS[@]}" xpkg.build.provider-litellm

PACKAGE_FILE="$BUILD_ROOT/provider/_output/xpkg/linux_amd64/provider-litellm-${PACKAGE_VERSION}.xpkg"
[[ -f "$PACKAGE_FILE" ]] || {
  echo "missing built package: $PACKAGE_FILE" >&2
  exit 1
}
install -m 0644 "$PACKAGE_FILE" "$OUTPUT_DIR/$(basename "$PACKAGE_FILE")"
echo "Built ${PUBLISH_REGISTRY}/provider-litellm:${PACKAGE_VERSION}"
echo "Package file: ${OUTPUT_DIR}/$(basename "$PACKAGE_FILE")"

if [[ "$MODE" == "--push" ]]; then
  make -C "$BUILD_ROOT/provider" "${MAKE_ARGS[@]}" "XPKG_REG_ORGS=${PUBLISH_REGISTRY}" xpkg.release.publish
fi
