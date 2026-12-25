# Attendant

Attendant runs one headed Google Chrome Stable process per profile, with its own
Xvfb display and exclusively locked directory. Attendant connects to Chrome's
private debugging socket in normal operation and attaches only to tabs it creates for
providers. Login windows and popups share the profile but stay unmanaged. If that connection drops,
Attendant reconnects and rebuilds its managed tabs. Owner windows and the remote
desktop stay open. A browser or service restart preserves only state Chrome
saved to disk.

Sites can detect automation and may refuse sign-in even in an owner window.

## Run the image

Build `//attendant:image` or load it with `bb run //attendant:load`. Mount a
persistent directory writable by UID 1000. Use a fresh directory for each
installation. Mount the configuration, provider modules and token files
read-only. Pass the following arguments to the image.

```sh
--state-dir /data --config /config/attendant.yaml --owner-token-file /secrets/owner
```

Use a distinct random bearer token for each role, with at least 32 printable
ASCII characters and no spaces. Each file contains one token with an optional
trailing newline. Restart to reload configuration and tokens. Run with an init
process to reap browser descendants and support Chrome's sandbox. The isolated
Docker test disables that sandbox.

By default the service listens on loopback port 8080. Use `--host 0.0.0.0` only
on a trusted network and terminate TLS before forwarding remote requests.
Keep the browser's own loopback debugging port private.

## Optional Authentik login

Pass `--owner-origin https://attendant.example` to use the owner dashboard
without sharing the API token with a web browser. Configure the OIDC issuer,
client ID, client secret, session secret and exact owner subject using
`ATTENDANT_ISSUER`, `ATTENDANT_CLIENT_ID`, `ATTENDANT_CLIENT_SECRET`,
`ATTENDANT_SESSION_SECRET` and `ATTENDANT_ALLOWED_SUBJECT`. Register
`/auth/callback` on that origin. Expose only the dashboard, its assets,
`/auth` routes and `/owner` routes through the TLS gateway.

Signing out, signing in again or reaching the identity expiry closes the
dashboard session and any attached viewer. The platform logins remain in
the persistent browsers. Neither CDP nor evaluation accepts dashboard cookies.

## Sign in and run a provider

In `attendant.yaml`, declare each browser profile and provider once. A connection
runs one provider on one profile. Two connections can use the same module with
separate logins, enabled states and saved account bindings.

```yaml
profiles:
  primary: {}
  alternate: {}
providers:
  shop:
    module: shop.js
    url: https://shop.example/app
    login_url: https://shop.example/login
    api_base: https://shop.example/api/
connections:
  shop: { profile: primary, provider: shop }
  shop-alt: { profile: alternate, provider: shop, enabled: false }
```

The service reads YAML 1.2 and rejects duplicate keys, unknown fields and
unresolved references. Module paths are absolute or relative to the YAML file.
The login URL defaults to the app URL. Connections default to `enabled: true`
and `timeout_seconds: 30`. Set `account_id` on a connection to require an exact
match. Otherwise the first reported account ID becomes the saved binding.
A later mismatch blocks calls. To deliberately switch accounts, pause requests,
wait for outstanding work to finish and configure the new ID before restarting.
A provider without an account ID cannot detect account switches.

Visit `/` and enter the owner token or sign in with Authentik when configured.
Choose **Sign in** next to a provider to open the desktop and its login page
in a separate Chrome window. Providers keep running. Closing the viewer leaves
the browser and its windows open. If you're already on the desktop, select a provider in the toolbar above the browser and
use **Open login page** to open its sign-in URL in a separate window.
**New window** opens a blank browser window.
Use **Retry** if the managed tab needs to reload to see the new session.
**Focus tab** brings the managed page forward. Normally, exiting the desktop leaves the
browser, CDP and requests running. Each viewer uses a single-use WebSocket
ticket valid for 20 seconds. x11vnc runs only for an attached viewer.

The profile header shows whether Chrome is running, whether Attendant has
a CDP connection and whether an external debugger is attached. Provider rows
report individual session health. Pause requests before switching accounts.

**Manual sign-in** opens the configured login URL after restarting Chrome
on the same profile. This closes all windows on that profile. Providers,
debugging and API requests stop for that profile only. You can still use
**Enable local key**. Wait for sign-in to complete before leaving the desktop.

Attendant allows 15 seconds to reconnect after disconnect, then restarts Chrome
and resumes enabled providers. If nobody connects, it resumes after two minutes.
Only state Chrome saves to disk survives. A service restart returns to normal
operation. Neither path changes provider toggles, account bindings or request
pause settings.

`POST /connections/{name}/manual-login` returns 202 or 409 if the browser
is unavailable or busy with a viewer, debugger, request or another transition.
`GET /profiles` includes the selected connection in `manualLogin` and the
automatic resume countdown in seconds in `resumeIn`. Both are nullable.

Other controls use POSTs to `/connections/{name}/{enable,disable,retry,login,focus}` and
`/profiles/{profile}/{pause,resume,window,desktop}`. Pause blocks new evaluations
across that profile. Disable retires one provider. Both settings survive restart.

## Evaluate a function

Send a bearer-authenticated `POST /connections/shop/evaluate` with JSON like this.

```json
{
  "function": "async ({ path }) => { const r = await attendant.fetch(path); return { status: r.status, data: await r.json() }; }",
  "args": { "path": "items" }
}
```

The function runs in the managed document and receives `args` as data.
`attendant.fetch` resolves paths relative to `api_base` and passes a credentialed
Request to the current installation or the browser's fetch implementation.
The helper checks the initial API origin. Browser cookie and CORS rules apply.
Use `attendant.signal` for other work that should stop with the call.

**This grants arbitrary JavaScript on every connection.** Use the owner token
by default. To separate HTTP permissions, pass
`--evaluation-token-file /secrets/evaluation`. Then only that token
can evaluate and only the owner can control the service, desktop or CDP. Keep
both private. The API helper cannot confine arbitrary JavaScript.

One evaluation runs at a time per profile. A successful call returns the JSON
result directly. Requests are limited to 1 MiB and results to 4 MiB. HTTP 409
means the function was refused before dispatch. A timeout, lost connection or
HTTP 502 can mean the operation already took effect. Attendant never replays it.

## Delegate reads through the managed page

Pass `--fetch-token-file /secrets/fetch` to enable `GET /proxy/{name}/{path}`
on the private service. Only the fetch token grants access to this route. If
the file argument is omitted the endpoint is disabled.

**The fetch token grants GET access to every connection and path.** Keep
it private to a trusted gateway. Enforce each caller's permitted connections
and paths at that gateway before supplying the upstream token. Keep `/proxy`
off the public gateway. Attendant accepts simple unescaped path segments
and rejects queries, dot segments and redirects.

The managed page uses the installation's usual fetch with the request path
resolved from the root of the configured API origin. Caller headers and
bodies stay out of the browser. Attendant returns the status, Content-Type
and bytes from the browser response, including error bodies. The 4 MiB
evaluation result limit includes base64 encoding for transport. Reads
queue behind other reads on the same profile and obey the usual pause and readiness checks.

## Attach a debugger

The owner token grants full control over **every profile**. Use a private client
and pass the bearer in the upgrade header. Restart with a new token to revoke it.

```ts
const browser = await chromium.connectOverCDP("wss://attendant.example/profiles/primary/cdp", {
  headers: { Authorization: `Bearer ${ownerToken}` },
});
const [context] = browser.contexts();
console.log(context.pages().length);
await browser.close(); // Disconnect this Playwright client.
```

One debugger may attach per profile. An upgrade can fail with 401 (missing
token), 403 (wrong token), 404 (unknown profile), 409 (busy) or 503 (starting).
Authenticated `GET /profiles` reports Chrome readiness (`ready`), the internal
CDP connection (`controllerConnected`), an external debugger (`attached`),
viewer presence, request pause and activity.

Keep the two unauthenticated endpoints internal. `GET /healthz` returns 200 when
all browsers are ready and 503 otherwise. `GET /metrics` exports Prometheus
browser and CDP metrics by profile, plus connection readiness and evaluation outcomes. Browser RSS sums process RSS,
counting shared pages more than once. CPU sampling can miss short-lived processes.

## Write a provider

**Keep Attendant core provider-independent.** Put platform URLs in configuration
and authentication details in provider modules. The gateway owns per-caller
path grants. Consumers interpret responses. The runtime manages browsers,
lifecycle and request dispatch.

Default-export an async `install` function matching [`Install`](provider.ts) from
`//attendant:provider`. Its result supplies a stream of session observations and
optionally overrides credentialed browser fetch. Compile TypeScript before mounting
it. Bundle imports into one ES module. Attendant imports it via a temporary
blob URL in the application main frame. Sites that block these imports via
Content Security Policy need further integration work. No code runs on
cross-origin login redirects.

[The example](example.ts) keeps the site's client in the installation closure.
Its observer checks the account immediately, then reacts to site events. Each
request carries its own cancellation signal. Retiring the installation stops
both observation and outstanding requests that honor cancellation.

Run `bbr test //attendant:example_test` to type-check the example and exercise
its lifecycle with a synthetic client. Run `bbr test //attendant:test_image`
to exercise the same compiled provider against a fixture site in the packaged
browser. See [the design](PLAN.md) for remaining validation and rollout work.

## Cluster access

Open [Attendant](https://attendant.allegedly.works/) and sign in with Authentik.
Choose **Sign in** for a platform, complete any prompts in its remote desktop,
and click **Retry**. To sign in with a physical security key, see
[desktop security keys](webauthn/README.md). The viewer needs a compatible
Chrome release and the [workstation policy](../nix/nixos/modules/workstation.nix).
Forwarding starts off for each desktop and requires local confirmation.

The gateway exposes the dashboard and desktop only. Call the `platforms`
service inside the `attendant` namespace for the private bearer API. Use
`platforms-owner` for CDP and `platforms-evaluation` for evaluation.
The dashboard calls `billing.attendant.svc:8081` with `platforms-billing`.
The [nginx sidecar](../cluster/cdk8s/attendant-nginx.conf.template) checks the
original method and target before supplying the private `platforms-fetch`
credential. Only the sidecar and Attendant need this unrestricted fetch token.
The [deployment](../cluster/cdk8s/attendant.py) generates `attendant.yaml`.
The provider image supplies only the JS modules used at runtime.

The cluster blocks nested user namespaces. This deployment runs Chrome with
`--no-sandbox` in a nonroot pod with its own user namespace, runtime-default
seccomp, no capabilities or service account token, and a read-only root
filesystem. Treat both profiles as one trust boundary. A compromised renderer
could access both profiles.
