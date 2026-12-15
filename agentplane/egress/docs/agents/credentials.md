# Use credentials through the proxy

Run `agentplane egress rules` (`--json` prints the raw response fields).
Preserve the configured proxy and CA trust for this call and subsequent protected traffic.

## Build the request from a live rule

Choose a rule covering the intended host, HTTP method, and path. Read the credential's description:
it identifies whose authority you will use. Send its exact `placeholder` according to its `targets`
(`agentplane egress rules` prints each as the header or field to send; `--json` has the raw `method`,
`header`, `scheme` and `field`):

- `METHOD_SCHEME_TOKEN`: use the declared `header` and `scheme`, such as `Authorization: Bearer <placeholder>`.
- `METHOD_WHOLE_VALUE`: the entire declared `header` value is the placeholder.
- `METHOD_BASIC_USERNAME`, `METHOD_BASIC_PASSWORD`, or `METHOD_BASIC_WHOLE`: put the placeholder in the
  declared Basic authentication component of the `header`; let your HTTP client encode that component
  normally.
- `METHOD_JSON_FIELD`: the entire string value of the top-level JSON `field` is the placeholder.
  Follow the rule's body constraints; nested fields and arbitrary interpolation are unsupported.
- `METHOD_POSTGRES_PASSWORD`: use the placeholder as the PostgreSQL password. The rule reports
  the hostname, database and username; the database role limits what SQL the connection may run.

A target carries only the fields its method uses, so a field it lacks is absent. A placeholder must
occupy the declared component exactly; a substring or a different presentation will not substitute. Do not redact,
rename, or replace it with `$TOKEN`, `<redacted>`, or a made-up value. Never obtain, print, or
persist the substituted real credential. A literal placeholder is not the real secret.

The placeholder is `agentplane-credential-<name>`, where `<name>` is the EgressCredential's
`metadata.name`, not a PolicySet name. If you already know that exact credential name, its derived
literal is usable after checking the current route and presentation; no PolicySet lookup is needed
just to construct it. Substitution still requires the rule's nonempty, nonzero UID pin to match the
live EgressCredential. A missing or unresolved pin, or a same-name replacement, leaves the
credential unavailable; `agentplane egress rules` omits its presentation details. When available,
the rules response gives the literal directly.

Preserve proxy settings in child tools. A placeholder forwarded to a different machine or remote
execution service may remain inert: that process does not inherit your Sandbox's substitution
path or workload identity. Establish a supported authentication path for that execution environment.

## PostgreSQL

Connect to the local PostgreSQL relay, not the database directly. In a Pod Sandbox the relay is
`127.0.0.1:15432`; KubeVirt guests use `10.0.2.1:15432` and Firecracker guests use
`192.0.2.1:15432`. Use the rule's hostname as `host` so
TLS sends it as SNI, and its database and username unchanged. For example:

```sh
PGPASSWORD=agentplane-credential-prod-db-reader \
psql "host=db.example.com hostaddr=127.0.0.1 port=15432 dbname=app user=app_reader \
sslmode=verify-full sslrootcert=$SSL_CERT_FILE gssencmode=disable"
```

The route must be enabled in the deployment. `psql` reports proxy refusals as PostgreSQL errors;
check the live PostgreSQL rule and credential before retrying.

### Agentplane staging databases

If `agentplane egress rules` lists `agentplane-postgres-read`, a Pod Sandbox can check the Sampler connection with

```sh
PGPASSWORD=agentplane-credential-agentplane-postgres-read \
psql "host=postgres-ro.agentplane-staging.svc.cluster.local hostaddr=127.0.0.1 port=15432 \
dbname=central_sampler user=agentplane_reader sslmode=verify-full sslrootcert=$SSL_CERT_FILE gssencmode=disable" \
  -X -c 'SELECT current_database(), pg_is_in_recovery()'
```

Choose another `dbname` from the same rule to switch services. History uses `sandbox_service` and
Sessions uses `session_dispatcher`. The replica can lag or be unavailable during failover.
PostgreSQL limits the reader to reviewed service tables. Results can include private conversations,
tool output and captured HTTP bodies across Identities. Prefer aggregates for storage diagnostics.

## Diagnose a refusal

Inspect the response status and `x-agentplane-egress` header. The JSON object identifies its source and a reason
such as `no-rule`, `placeholder-unresolved`, `credential-unavailable`, or `unavailable`.
Re-read your effective rules and compare the actual destination, method, path, and presentation.
A downstream service can separately reject authentication or authorization after egress succeeds.
For a Git smart HTTP request, `protocol-content-encoding-unsupported` means the proxy rejected
the request encoding. Fetch requests may use gzip; push requests must be uncompressed.
For pushes, `git-push-ref-not-allowed` means the destination does not match a granted branch
pattern; `git-push-operation-not-allowed` means the pattern matches but the requested create,
update, or delete is not granted. Other push reasons identify malformed commands, an unsupported
capability, or an unverified fast-forward. The HTTP response also includes a short explanation.
If Git only prints an HTTP status, inspect the response headers with
`GIT_TRACE_CURL=1 GIT_TRACE_CURL_NO_DATA=1`; keep trace logs private.

Report a missing route, credential, or unavailable proxy with the intended operation and scope.
Use an independently authorized alternative, or request a narrow temporary PolicySet through the
workflow in `/actions/kubernetes.md`. Do not bypass the proxy, disable
certificate verification, reuse another account's credentials, or repeatedly retry an unchanged
denied call.
