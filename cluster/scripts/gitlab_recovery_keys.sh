#!/usr/bin/env bash
set +x
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
escrow=secrets/gitlab-recovery.sops.json
rails=gitlab-rails-secret
shell_keys=gitlab-gitlab-shell-host-keys
names=("$rails" "$shell_keys")

fail() {
  echo "$*" >&2
  exit 1
}

# Canonical JSON lets us verify exact key sets and bytes without printing them.
validate() {
  jq -ceS --arg rails "$rails" --arg ssh "$shell_keys" '
    select((keys == ([$rails, $ssh] | sort))
      and (.[$rails] | has("secrets.yml"))
      and (.[$ssh] | has("ssh_host_rsa_key") and has("ssh_host_ecdsa_key") and has("ssh_host_ed25519_key")
          and has("ssh_host_rsa_key.pub") and has("ssh_host_ecdsa_key.pub") and has("ssh_host_ed25519_key.pub"))
      and all(.[][]; type == "string" and length > 0))
  '
}

live_keys() {
  kubectl -n gitlab get secrets "${names[@]}" -o json \
    | jq -c '.items | map({key: .metadata.name, value: .data}) | from_entries' | validate
}

read_escrow() {
  sops decrypt --input-type json --output-type json "$1" | validate
}

case "${1:-}" in
  capture)
    live=$(live_keys)
    tmp=$(mktemp "$escrow.XXXXXXXX")
    trap 'rm -f "$tmp"' EXIT
    printf '%s' "$live" | sops encrypt --filename-override "$escrow" >"$tmp"
    saved=$(read_escrow "$tmp")
    [[ $saved == "$live" ]] || fail "Escrow round-trip differs from live keys."
    mv "$tmp" "$escrow"
    echo "Verified and wrote $escrow"
    ;;
  verify)
    saved=$(read_escrow "$escrow")
    live=$(live_keys)
    [[ $saved == "$live" ]] || fail "Escrow differs from live keys."
    echo "Both live Secrets match $escrow"
    ;;
  restore)
    saved=$(read_escrow "$escrow")
    missing=()
    for name in "${names[@]}"; do
      current=$(kubectl -n gitlab get secret "$name" --ignore-not-found -o json | jq -cS '.data')
      expected=$(printf '%s' "$saved" | jq -cS --arg name "$name" '.[$name]')
      if [[ -z $current ]]; then
        missing+=("$name")
      elif [[ $current != "$expected" ]]; then
        fail "Existing gitlab/$name differs from escrow. Resolve the recovery point first."
      fi
    done
    for name in "${missing[@]}"; do
      printf '%s' "$saved" | jq -c --arg name "$name" '
        {apiVersion: "v1", kind: "Secret", type: "Opaque",
         metadata: {name: $name, namespace: "gitlab"}, data: .[$name]}
      ' | kubectl -n gitlab create -f - -o name 2>/dev/null || fail "Could not create gitlab/$name."
    done
    live=$(live_keys)
    [[ $saved == "$live" ]] || fail "Restored Secrets differ from escrow."
    echo "Both restored Secrets match $escrow"
    ;;
  *) fail "Usage: $0 {capture|verify|restore}" ;;
esac
