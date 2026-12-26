# Squid egress-proxy spike

Retired experiment in combining Haku's proxy and cache. Retained
[configuration](app/squid.conf) · [credential rules](app/credentials.conf.tmpl)
· [earlier alternatives and Squid 3.5 results](https://github.com/agentydragon/ducktape/blob/52e1bfa5a1/cluster/docs/plans/agent_egress_proxy_options.md)

**Use synthetic credentials only.** The echo origin returned request headers,
section 11 debugging logged upstream headers and the test configuration
accepted certificate errors.

## Findings

2026-08-10, Squid 7.6-VCS on Alpine 3.23. The `/dev/shm` workaround and
`security_file_certgen` initialization both worked. Three rules shared
`Authorization`. After `ssl_bump`, the echo origin observed the following.

| Input                                 | Result                                                                |
| ------------------------------------- | --------------------------------------------------------------------- |
| `Bearer spike-bearer-placeholder`     | Synthetic bearer substituted                                          |
| Basic with base64-encoded placeholder | Synthetic password substituted, usable for the Git HTTPS header shape |
| Bearer scoped to `example.invalid`    | Unchanged on rerun                                                    |
| Unrelated bearer or absent header     | Unchanged                                                             |

**Scope both operations.** Initially the third case lost its header.
`request_header_access ... deny` stripped a matching placeholder everywhere,
while `request_header_add` required the named destination. Applying the same
placeholder **and** destination ACLs on both lines preserved unrelated
headers at other allowed hosts. Bearer and Basic substitution still worked
at the intended origin. This pass-through behavior belongs to the spike.
[Agentplane's decision rules](../../../../agentplane/egress/SPEC.md#decision)
refuse unmatched known placeholders.

- **Cache.** `cache deny has_auth` produced `detail=no-cache`. Both anonymous
  fetches reported `fwd=stale`. The origin lacked freshness metadata, so
  the experiment established no cache hit.
- **Caller.** `X-Spike-Client` reported `127.0.0.1` because the client ran
  inside the proxy container. Distinguishing callers needs a second Pod.
  No ICAP result was recorded here.
- **Earlier failure.** Squid 6.12 decrypted CONNECT but returned
  `ERR_SECURE_CONNECT_FAIL` upstream. Direct TLS 1.3 worked from the same
  Pod. Only `squid -k parse` flagged the obsolete `DONT_VERIFY_PEER` flag.
  The fixture used `sslproxy_cert_error` for its test origin.

## Reproduction inputs

The [retired deployment and fixtures](https://github.com/agentydragon/ducktape/tree/1cd0ef2385/cluster/archive/2026_09_squid_egress_spike/k8s/app)
include the echo origin, test CA setup, fake credentials, ICAP stub and
NetworkPolicy. The historical probe sent the four cases through
`http://127.0.0.1:3128` to
`https://echo-origin.squid-egress-spike.svc.cluster.local:8443/` and
compared echoed headers with Squid's upstream log.

The final [Dockerfile](https://github.com/agentydragon/ducktape/blob/62387f53477a139fdfa0681759f1c421b5653a39/cluster/images/squid-ssl/Dockerfile)
and [publishing workflow](https://github.com/agentydragon/ducktape/blob/62387f53477a139fdfa0681759f1c421b5653a39/.github/workflows/squid-ssl-image.yml)
used Debian's `squid-openssl`. Recheck package, registry and image pin
before restoring automation. Reflect only the [image pull credential](../../../docs/container-images.md#gitlab-hosted-images).
The old ExternalSecret failed with `denied by spec.condition`. Admitting the
namespace to that store would have exposed every Secret in `flux-system`.
