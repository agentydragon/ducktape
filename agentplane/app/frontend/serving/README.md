# Static frontend

`//agentplane/app/frontend/serving:static_image` packages the React bundle and service worker on
the pinned unprivileged nginx base. CI publishes it as `agentplane-frontend`, separately from the
`agentplane-app` Go API image. The API process runs as `1000:1000`, listens on port 8080, and accepts a
read-only root filesystem with one writable `/tmp` volume. `/healthz` reports local server health.

The Kubernetes Gateway shares one hostname between the two Services:

| Match                                                                                          | Service    |
| ---------------------------------------------------------------------------------------------- | ---------- |
| Exact `/`, `/index.html`, `/main.js`, `/main.css`, `/sw.js`, `/favicon.svg`; prefix `/chunks/` | `frontend` |
| All remaining paths, including auth and streams                                                | `app`      |

The UI uses hash routing, so `/#/threads/...` loads the root document. Existing API URLs and OIDC
callbacks stay intact. nginx serves files only and has no API proxy, runtime credentials, Kubernetes
token or outbound network access. The API owns authentication, CSRF protection and Electric access.

The shell keeps its fixed `/main.js` and `/main.css` names. Every other script and stylesheet is
content-hashed under `/chunks/`, including the libraries from the first load, so a deploy that changes
only app code leaves them cached ([`vite_bundle`](../../../../devinfra/js/vite_bundle.bzl)).

`:site` ([`static_site.py`](static_site.py)) merges the bundle and `sw.js`, writes a gzip copy of each
text file for `gzip_static` (the Gateway does not compress), and writes an nginx map from each URI to
an ETag of its content. nginx's own ETag (mtime and size) is off because Bazel normalizes mtimes, so
two builds of the same size would share it; Last-Modified is cleared for the same reason.

| Response                        | `Cache-Control`                       |
| ------------------------------- | ------------------------------------- |
| `/chunks/*`                     | `public, max-age=31536000, immutable` |
| Every other file                | `no-cache`, revalidated by ETag       |
| Errors, missing chunks included | `no-store`                            |

A rollout reaches a browser on its next page load: `index.html`, `main.js` and `main.css` answer
304 while unchanged. While Pods roll, those three and the chunks they name can come from different
versions; revalidation does not keep the mix past the roll. `sw.js` revalidates too, so push handling
updates.
A tab left open across a deploy can still request a chunk the new Pods no longer serve. Missing assets
return 404 instead of the HTML shell.

`:site` also stamps `index.html` with an `agentplane-build` meta tag, a hash of every other served
file's ETag. An open tab compares its own with the served one when it returns to the foreground or a
chunk fails to load, and offers a reload ([`new_version.tsx`](../shell/new_version.tsx)).

Run `bbr test //agentplane/app/frontend/serving:test_static_image` for the real image, read-only
filesystem, compression, cache headers, revalidation, the build stamp, asset types and missing-path
behavior. App browser tests compose this same image with the API behind their TLS HTTP/2 ingress,
including root-scope service-worker registration.
