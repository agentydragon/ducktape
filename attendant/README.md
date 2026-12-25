# Attendant

Attendant keeps a headed Chromium browser running for each configured profile.
Each gets an Xvfb display and an exclusively locked directory. A debugger can
disconnect and reconnect to the same tabs. After a browser or service restart,
only state that Chromium persisted to disk is guaranteed to survive.

## Run the image

Build `//attendant:image` or load it with `bb run //attendant:load`. Supply
`ATTENDANT_OWNER_TOKEN` from a secret (at least 32 random printable ASCII characters,
no spaces). Mount a persistent directory writable by UID 1000 and pass the image
arguments `--state-dir /data --profile primary --profile alternate`. Use a fresh
directory for each installation. Run with an init process to reap browser descendants
and support Chromium's sandbox. The isolated Docker test disables that sandbox.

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

Mount a JSON file and self-contained JavaScript modules read-only, then add
`--connections /config/connections.json`. Keys name connections. Each profile
must also have a `--profile` argument. The service reads these files at startup.
For example, a provider for a hypothetical site could use this config.

```json
{
  "shop": {
    "profile": "primary",
    "url": "https://shop.example/app",
    "login_url": "https://shop.example/login",
    "api_base": "https://shop.example/api/",
    "module": "shop.js",
    "timeout_seconds": 30,
    "enabled": true
  }
}
```

Paths are relative to the JSON file. The login URL defaults to the app URL.
The last two fields show their defaults. Set `account_id` to require an exact
match. Otherwise the first reported account ID becomes the saved binding.
A later mismatch blocks calls. To deliberately switch accounts, pause requests,
wait for outstanding work to finish and configure the new ID before restarting.
A provider without an account ID cannot detect account switches.

Visit `/` and enter the owner token or sign in with Authentik when configured.
**Sign in** opens a
separate Chrome window on that profile's desktop. Complete the site's login.
Use **Retry** if the managed tab needs to reload to see the new session.
**Focus tab** brings the managed page forward. Exiting the desktop leaves the
browser, CDP and requests running. Each viewer uses a single-use WebSocket
ticket valid for 20 seconds. x11vnc runs only for an attached viewer.

`GET /connections` reports the last observed state. The dashboard uses authenticated
POSTs to `/connections/{name}/{enable,disable,retry,login,focus}` and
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
by default. To separate HTTP permissions, set a distinct
`ATTENDANT_EVALUATION_TOKEN` with the same length rules. Then only that token
can evaluate and only the owner can control the service, desktop or CDP. Keep
both private. The API helper cannot confine arbitrary JavaScript.

One evaluation runs at a time per profile. A successful call returns the JSON
result directly. Requests are limited to 1 MiB and results to 4 MiB. HTTP 409
means the function was refused before dispatch. A timeout, lost connection or
HTTP 502 can mean the operation already took effect. Attendant never replays it.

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
Authenticated `GET /profiles` reports browser readiness, debugger and viewer presence, request pause and activity.

Keep the two unauthenticated endpoints internal. `GET /healthz` returns 200 when
all browsers are ready and 503 otherwise. `GET /metrics` exports Prometheus
browser and CDP metrics by profile, plus connection readiness and evaluation outcomes. Browser RSS sums process RSS,
counting shared pages more than once. CPU sampling can miss short-lived processes.

## Write a provider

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

The `platforms` service in namespace `attendant` has no public route. From
a workstation with cluster access, run the following in separate terminals
(the second command uses a Wayland clipboard).

```sh
kubectl -n attendant port-forward service/platforms 8080:8080
kubectl -n attendant get secret platforms-owner -o jsonpath='{.data.token}' | base64 --decode | wl-copy
```

Open <http://localhost:8080/> and paste the owner token. Keep the port forward
on loopback. The `platforms-evaluation` secret holds the separate evaluation
token. Neither token belongs in a URL. The older OIDC desktop uses a separate
Service and PVC. The new profiles start empty and remote sign-in has no access
to a local USB security key.

The cluster blocks nested user namespaces. This deployment runs Chromium with
`--no-sandbox` in a nonroot pod with its own user namespace, runtime-default
seccomp, no capabilities or service account token, and a read-only root
filesystem. Treat both profiles as one trust boundary. A compromised renderer
could access both profiles.
