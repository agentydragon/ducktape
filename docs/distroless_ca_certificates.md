# System CA certificates in distroless images

For system trust, add the [shared CA layer](../third_party/debian_slim/BUILD.bazel)
to the image or [mount the cluster bundle](../cluster/cdk8s/AGENTS.md#outbound-tls-from-a-workload).
The `rules_distroless` apt layer unpacks loose certificates under
`/usr/share/ca-certificates` without running `update-ca-certificates`.
Use the same PEM layer on bookworm and trixie; never assemble one at runtime.

```python
tars = [
    "@my_apt//:flat",
    "//third_party/debian_slim:cacerts",
    ":layers",
],
```

The layer installs `/etc/ssl/certs/ca-certificates.crt`, the default for
Git, curl and the OpenSSL CLI. Set `SSL_CERT_FILE` to that path for OpenSSL
consumers (see [the Beancount exporter](../finance/beancount_export/BUILD.bazel)
for `py_image_env(extra_env=...)`).

- **pygit2/libgit2:** the exporter’s pygit2 1.20.1 Linux wheel reads
  `SSL_CERT_FILE` at startup. For backends that ignore it, call
  `pygit2.settings.set_ssl_cert_locations("/etc/ssl/certs/ca-certificates.crt", None)`.
- **[httpx2](../nix/packages/httpx2.nix)** (FastMCP 4 / mcp-sdk v2) needs system
  trust. Its `truststore` uses OpenSSL’s default verify paths on Linux.
- **requests, httpx and reqwest with webpki roots** bundle their own roots
  (certifi or webpki). Those defaults need no CA layer.
