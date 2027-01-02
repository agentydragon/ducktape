#!/usr/bin/env bash
# Start the built Attic image (`result`, a docker archive) on SQLite and local storage, then mint a
# token with `atticadm` the way the JWT rotator does through `kubectl exec`.
set -euo pipefail
image="$(docker load -i "$(readlink -f result)" | sed -n 's/^Loaded image: //p')"
config="$(mktemp -d)"
trap 'docker rm -f attic-smoke >/dev/null 2>&1 || true; rm -rf "$config"' EXIT
cat >"$config/server.toml" <<'TOML'
# Docker's default bridge has no IPv6, unlike the cluster's `[::]:8080`.
listen = "0.0.0.0:8080"

[database]
url = "sqlite:///data/server.db?mode=rwc"

[storage]
type = "local"
path = "/data/storage"

[chunking]
nar-size-threshold = 65536
min-size = 16384
avg-size = 65536
max-size = 262144
TOML
chmod 0755 "$config" && chmod 0644 "$config/server.toml"
docker run -d --name attic-smoke -p 8080:8080 --tmpfs /data \
  -e ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64="$(head -c 32 /dev/urandom | base64 -w0)" \
  -v "$config:/config:ro" "$image" -f /config/server.toml --mode monolithic
curl --fail --silent --show-error --retry 20 --retry-all-errors --retry-delay 1 \
  -o /dev/null http://127.0.0.1:8080/
token="$(docker exec attic-smoke atticadm -f /config/server.toml make-token --sub smoke --validity '1 day' --pull smoke)"
[[ -n "$token" ]]
