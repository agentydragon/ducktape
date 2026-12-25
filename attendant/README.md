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
Authenticated `GET /profiles` reports `ready` and `attached` for each profile.
Readiness describes browser availability. Site login checks come later.

Keep the two unauthenticated endpoints internal. `GET /healthz` returns 200 when
all browsers are ready and 503 otherwise. `GET /metrics` exports Prometheus
browser and CDP metrics by configured profile. Browser RSS sums process RSS,
counting shared pages more than once. CPU sampling can miss short-lived processes.

## Write a provider

[provider.ts](provider.ts) exports the contract from `//attendant:provider`.
[example.ts](example.ts) uses `satisfies CreateProvider` to type-check a provider
without widening its inferred type. Run `bbr build //attendant:example` to check it.
The [design](PLAN.md) describes future provider execution and interactive login.
