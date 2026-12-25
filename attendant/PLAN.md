# Attendant v0 — delegate requests through a signed-in web application

Sign in once through a remote browser. Attendant runs the real frontend in a
dedicated tab and lets trusted callers use its authenticated API. Notify the owner when the
site needs attention. Measure success by how often the owner has to intervene and whether
the intended API calls still work after a restart or token expiry.

**Provider boundary.** Attendant core must remain provider-independent. Put
platform behavior and API policy in provider modules and deployment configuration.
A new provider should require no changes to the service. See [the implementation
rules](AGENTS.md).

**Implemented in this PR.** The [browser service](README.md) runs persistent
profiles with a desktop, Chrome DevTools Protocol (CDP), metrics and controls.
It installs configured modules in managed tabs, observes session state and runs
trusted evaluations. The image test uses the compiled TypeScript example.
Recording and notifications remain future work. The dashboard currently shows current state without history.

Start with OpenAI Platform credits for two accounts and Anthropic Console credits.
ChatGPT conversation history follows.

## How does a login get into Attendant?

**V0 starts with an empty profile and interactive sign-in.** Open the site in Attendant,
let the owner complete the site's own login, SSO, MFA or CAPTCHA, then verify access
from a managed page. Reuse that profile until the owner needs to intervene again.
This gives each platform the same starting point without writing a login protocol or
exporter. Test that the hosted browser can actually complete each site's challenges.

Importing a signed-in session from local Chrome could save time later. Defer it until a
specific platform justifies the work. A successful login may depend on state that cannot
be transferred. Keep interactive sign-in available even if an importer exists.

## Who owns the browser?

One service in one pod. Give each active **profile** its own Chrome process, private
persistent user data directory and exclusive writer. A **connection** names
a platform in a profile. A profile can host several connections. A connection owns one
application page while active.

| Connection        | Profile     | First useful request                         |
| ----------------- | ----------- | -------------------------------------------- |
| `openai`          | `primary`   | Read dashboard credit grants                 |
| `openai-alt`      | `alternate` | Read the other account's grants              |
| `anthropic`       | `primary`   | List organizations and read prepaid credits  |
| `chatgpt` (later) | `primary`   | List conversations and page through messages |

## How do the desktop, debugger and proxy coexist?

**Use one headed Google Chrome Stable instance on one Xvfb display per profile.** The owner opens a
separate window in that same browser. Keep managed tabs alive and visible for
debugging. Desktop use, a CDP debugger and proxy requests can all run at once.
Opening the desktop alone never takes over the profile. The exclusive lock on the persistent directory only
prevents a second browser from writing the same profile.

In normal operation Attendant uses a single browser-level CDP connection on loopback. It attaches
to the target IDs returned when it creates provider tabs. It never auto-attaches
to pages, popups or frames. An external owner debugger controls its own sessions.
If the connection drops, keep Chrome and Xvfb running. On reconnect, identify
a managed tab by its Chrome target ID. Retire it only if it is still blank or
on the configured origin, then start a fresh provider. Leave owner windows
and cross-origin login redirects alone.

Ordinary sign-in uses a separate owner window in the same running profile. Opening
or leaving the desktop preserves providers, active requests and other tabs.
The dashboard reports Chrome, Attendant's CDP connection and the external
debugger separately.

Manual sign-in is an explicit exception. Restart only the chosen profile,
keep its exclusive lock and desktop key relay, and open the configured login
URL without a debugging socket or provider controller. After the viewer
disconnects, allow 15 seconds for reconnection before resuming normal operation.
If no viewer arrives, resume after two minutes. Keep the mode transient.

### Owner controls

Group the dashboard by profile. Show browser availability, resource use and CDP
attachment at the top. Each connection row shows its saved provider toggle, actual
health, last verified account and next action. Open the row for recent observations,
requests and failures.

| Control                 | Scope      | Effect                                                                                                               |
| ----------------------- | ---------- | -------------------------------------------------------------------------------------------------------------------- |
| Open desktop / Exit     | Profile    | Connect or disconnect the authenticated noVNC viewer. Leave windows, providers, CDP and request admission unchanged. |
| New window              | Profile    | Open an unmanaged Chrome window for the owner.                                                                       |
| CDP                     | Profile    | Show the WebSocket URL and attached debugger. Let the owner disconnect it independently.                             |
| Pause / Resume requests | Profile    | Stop or resume admission of external API calls. Leave observation, desktop and CDP running.                          |
| Provider on / off       | Connection | Persist whether Attendant should maintain the managed tab and its installation.                                      |
| Sign in                 | Connection | Connect the desktop and open the selected provider’s login URL in an unmanaged window.                               |
| Manual sign-in          | Profile    | Restart for exclusive owner access. Resume automatically after the viewer leaves.                                    |
| Open login page         | Connection | Open an unmanaged window at the selected provider’s login URL from the desktop toolbar. Allow redirects and popups.  |
| Focus tab               | Connection | Bring an existing managed tab into view for inspection.                                                              |

Keep controls outside the remote display so the owner can use them during a browser
dialog. Request pause is explicit. Reject new calls before dispatch, show any calls
still in flight and let them finish. Preserve the pause across viewer disconnects
and service restarts. Resuming admission still requires a healthy connection.
Other profiles stay available.

For example, to debug a login failure, pause external requests, leave the provider
on and attach a debugger. Sign in through the desktop while watching the managed
page. Once the provider verifies the intended account, resume requests. To debug
an actual proxy call, leave requests enabled throughout. Closing the viewer or
debugger changes neither toggle.

### What does enabling a provider guarantee?

**Enabled is desired state.** For each enabled connection Attendant works to
maintain one managed tab with one live installation. Show starting, ready, needs
sign-in, challenge, account mismatch, outage or integration failure separately.
An enabled connection can be unavailable. Track tabs by handles Attendant created,
never by URL or focus. Never adopt or close an unmanaged tab.

| Event                                     | Supervisor action                                                                                                                                         |
| ----------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Enable                                    | Create the managed tab at the application URL, install the provider and wait for verified access.                                                         |
| Same-document navigation                  | Keep the installation. Let the provider observe the application change.                                                                                   |
| Reload or new application document        | Invalidate the old installation and install afresh in the new document.                                                                                   |
| Sign-in redirect or challenge             | Show the required action. Wait for return to the application or owner retry. Never inject into the identity provider or spawn a loop of replacement tabs. |
| Owner navigates away from the application | Relinquish the tab to the owner and create a replacement. If the destination might be a login step, wait for the owner to resolve it.                     |
| Tab closes or crashes                     | Recreate the tab while enabled. Back off on repeated failures.                                                                                            |
| Browser restarts                          | Restore saved settings and rebuild enabled connections. Leave restored tabs of uncertain ownership alone.                                                 |
| Disable                                   | Stop admission, abort the installation and close only the tab still owned by this connection. Stop recovery attempts.                                     |

A successful login in the owner window can leave the managed page stale. Offer a
retry that reloads the managed application and verifies it there. Do not treat a
successful popup callback, an idle prompt click or the viewer disconnecting as
proof of access.

### What can go wrong with shared browser state?

Windows share cookies, origin storage, service workers and logout effects.
[Session storage](https://developer.mozilla.org/en-US/docs/Web/API/Window/sessionStorage)
and in-memory credentials can differ between pages. Start owner windows independently
of the managed tab, then preserve opener relationships within the site's login flow.

A manual account switch can race a proxy call. Show this risk while external requests
are enabled. Pause and drain before a deliberate switch. Block calls on a detected
identity mismatch until the owner confirms the new binding. Even a recent check
cannot guarantee which account an arbitrary script will use. Put accounts that
require isolation in separate profiles. Before unattended billing cutover, test
whether each provider can bind reads to the intended account or refuse the call.

### Why start headed?

A regular desktop handles redirects, popups and browser dialogs while the owner
and debugger can inspect the actual managed page. [Chromium's Linux notes](https://chromium.googlesource.com/chromium/src/+/main/docs/user_data_dir.md)
explain the display and profile constraints. Do not rely on assigning different
X displays to windows of the same browser. If focus interference becomes a problem,
try separate workspaces on the same display.

Revisit [headless Chrome](https://developer.chrome.com/docs/automation-and-testing/headless)
if measured savings justify streaming and routing input across multiple targets.
Switching modes for login would lose live document state. Experimental
[hidden targets](https://chromedevtools.github.io/devtools-protocol/tot/Target/#method-createTarget)
would complicate inspection and depend on the creating CDP session.

## What a caller gets

Start with one private HTTP endpoint, `POST /connections/{name}/evaluate`. One bearer
authorizes arbitrary page JavaScript on **every** connection. A request supplies an async
function and JSON arguments. Return a JSON value or a typed failure. For example, a caller
can supply this function with an organization as an argument.

```js
async ({ org }) => {
  const response = await attendant.fetch("/v1/dashboard/billing/credit_grants", {
    headers: { "OpenAI-Organization": org },
  });
  return { status: response.status, body: await response.json() };
};
```

`attendant.fetch(path, init)` resolves the path against the configured API base, constructs
a browser `Request` and uses the current installation's fetch path. The response stays
in the page until the caller selects what to return. Trusted evaluation code can also
use the page directly. Browser origin and CORS rules still apply. Pass arguments as
data. Serialize external calls per profile initially. Reject a busy or paused profile
and disabled or unverified connections before dispatch. Desktop and CDP presence
alone never make a profile busy. Give each call a deadline and response size limit.
On tab loss, timeout or disconnect after dispatch, treat effects as unknown. Never
replay automatically. Retire a wedged tab and recheck the connection before
accepting more work.

**Treat the bearer as control of every signed-in account.** Code can change data, read
sensitive responses and send data elsewhere. Keep evaluation on a private listener,
accessible only to trusted operators and development clients. Authenticate outside the
page. Keep the bearer, browser debugging socket and host APIs out of page JS. The viewer
requires authenticated owner access. Don't give the evaluation bearer to AIQuota or
ordinary agents.

AIQuota authenticates to the private [nginx sidecar](../cluster/cdk8s/attendant-nginx.conf.template).
It accepts only GET on the configured credit and organization paths and replaces
the dashboard bearer with Attendant's private fetch credential. Cilium limits
dashboard access to the billing port. Attendant dispatches through the existing
provider fetch method and returns the status, content type and response bytes.
AIQuota interprets the billing payload. Its token cannot evaluate JS, control the
desktop or open a debugger.

### CDP WebSocket API

Expose a browser-level WebSocket at `wss://<host>/profiles/{profile}/cdp`. A program
can attach directly to a running profile and debug the live managed pages even with
recording disabled. For example, using [Playwright](https://playwright.dev/docs/api/class-browsertype#browser-type-connect-over-cdp):

```js
const browser = await chromium.connectOverCDP("wss://attendant.example/profiles/primary/cdp", {
  headers: { Authorization: `Bearer ${ownerToken}` },
});
```

Authenticate the owner on the HTTP upgrade. Resolve the profile to its local browser
from server configuration. Keep the bearer out of URLs and the upstream handshake.
Reject missing credentials with `401`, insufficient authority with `403`, an unknown
profile with `404`, a second debugger with `409` and a starting browser with `503`.
After `101`, relay native CDP messages in both directions. Clients can use
`Target.getTargets` and attach to pages without an Attendant SDK or local helper.

**Browser-wide authority.** A debugger can affect sibling tabs and
[access session credentials](https://developer.chrome.com/blog/remote-debugging-port).
Selecting a target does not restrict authority. Neither the evaluation bearer nor the
billing credential opens a tunnel. Keep Chrome's debugging socket private.

Give the debugger a separate upstream connection from Attendant's controller. Close
both ends of the tunnel on disconnect or owner revocation. Debugger actions can
navigate, suspend or close a managed page. Apply the usual supervision and call
deadlines. Closing the tunnel cannot undo debugger actions.

## JavaScript provider interface

A provider module default-exports an async `install({ signal })` function matching
[`Install`](provider.ts). Gaffer-private supplies the application URL, API base,
module and API notes. Plain JavaScript works. Attendant calls `install` in the
managed document's main JS world on an allowed application origin. Never install on
owner pages or identity-provider popups.

**V0 assumes one document is enough.** Each installation runs in the main frame
of one managed tab. It can use the page's DOM, storage and exposed application
client. Its JS state lives only in that document. There is no extension, separate
background worker or injection into other tabs. Treat a document replacement as
the end of that installation, even if a browser later restores the old document.
[Background pages can freeze or be discarded](https://developer.chrome.com/docs/web-platform/page-lifecycle-api).
Test actual renewal and request completion before relying on a background timer.

Each call to `install` returns an `Installation`. Its `observeSession()` and optional
`fetch(request)` share the same closure. [The example](example.ts) acquires a site client once during
setup. A site that replaces its client during renewal can instead look it up on each
call. Keep state local to the installation, including when reinstalling in the same
document.

### How does a page ask for attention?

Attendant consumes one async stream per installation. The provider yields the
current session state promptly, including a challenge already visible at startup.
It can then use site events, DOM observations, polling or a combination. Subscribe
before reading so a change during the read can invalidate the result. For example,
if a challenge opens during an account lookup, immediately yield
`challenge_required` and discard the old response. A provider may also dismiss a
known idle prompt. Verify the session before reporting success.

Use a cheap authenticated read or equivalent frontend evidence. A login page
served as HTTP 200 fails verification. Return an account ID when available.
Distinguish an outage from a login prompt. Unexpected response shapes or missing
client APIs are integration failures.

Providers own polling intervals, retry limits and backoff. Share helpers for
common polling and abortable waits. Retry only known-safe verification reads,
within a bounded deadline. Report sign-in and challenge states without retrying.
Attendant owns notifications, identity comparisons and supervision. It consumes
the stream outside the caller request queue so waiting for a change never blocks
a proxy call.

If the stream fails or ends unexpectedly, mark the observation stale. After the
iterator settles, Attendant may start a fresh stream on the same installation.
Use backoff for repeated failures. If setup or the initial observation hangs, or
a pending read of the stream cannot be stopped, retire the installation. A quiet
event stream alone says nothing about session health. When fresh evidence is
required, wait for it or reinstall before admitting work.

### How do requests authenticate?

For ordinary cookie authentication Attendant uses credentialed `window.fetch`
for the configured API origin. An installation can override `fetch(request)` to
use the site's client or add application authentication. Preserve the request
signal, HTTP status and body. A thrown exception reports an execution failure.
Avoid calling `attendant.fetch` recursively. Dispatch a caller request once,
even if the provider might retry a similar read during verification.

Page JS cannot assume access to a token held in a private closure. Report a blocked
integration if no in-page request path exists. Requests must work with diagnostic
recording disabled.

### What gets cancelled?

Attendant creates an abort controller before installation. Pass its signal to
setup, listeners, verification reads and waits. The observer should release its
own resources on iterator exit and respond to abort even while waiting for events.
Restarting observation leaves the client and caller requests alive.

For each fetch, Attendant combines the installation signal, the operation deadline
and any caller cancellation into `request.signal`. Cancelling a single request
leaves its siblings and the observation stream alone. Cancellation is cooperative
and cannot undo a dispatched request.

On disable or replacement, stop admitting work for that connection, retire the
installation and abort its controller. Ignore late setup completions, observations
and fetch results. On navigation the old document may disappear before cleanup
runs. Wait for verified access from the new installation. Attaching a viewer or
debugger and pausing external requests leave the installation alive.

Let the frontend renew its own credentials. Verify the intended account where the site
exposes a stable identity. Require explicit owner confirmation to change that binding.
Keep organizations under the site's permission model. Callers may select any organization
the signed-in account can access. An organization denying billing access does not prove logout.

## When the owner needs to act

Show profile availability, last verified account check, last successful useful request,
latest failure and next action separately. Status reads use stored observations.
Notify once on transition to sign-in, challenge or account mismatch with a link
to the affected profile. Clear the alert after verification. Distinguish integration
failures from login problems. Keep the profile and last success through failed checks.

Record unredacted browser HTTP requests and responses by default, including headers and
available bodies. Proposed initial bounds per profile are 24 hours and 256 MiB, evicting
oldest first. Mark missing or truncated bodies. Store privately, separate from logs and
metrics. Offer owner-only HAR export. Exclude owner windows and login
popups by default. Pause profile capture before opening a sign-in window from the
dashboard. Explicit opt-in during sign-in can capture passwords and MFA. Even
ordinary recordings can contain reusable credentials. Show capture state and
provide a delete control.

## Delivery and acceptance

These are acceptance goals for the full rollout. See the [operator notes](README.md)
for the current API and the [image test](test_image.py) for the synthetic coverage.

1. **Desktop.** Exercise an owner window on the existing headed profile. Use a
   synthetic cross-origin sign-in with redirects, an opener and a popup on RBE.
   Check focus, slow links and viewer reconnect without closing windows, losing
   the login flow or interrupting another profile. Keep CDP attached throughout.
2. **Provider supervision.** Enable two connections in one profile. Exercise the
   lifecycle table above, including a login redirect that waits without creating
   more tabs. Assert one current installation per enabled connection, no calls
   through stale installations and no changes to unmanaged tabs. Restart the
   service with one connection disabled and the profile paused. Verify both
   settings survive. Check stream restart, listener cleanup and retry backoff.
3. **Proxy and debugging.** With the desktop and CDP both connected, run a real
   proxy call through a synthetic site using a rotating client. Also exercise
   cookie-only fetch and cross-origin reads. Pause new calls during a request,
   let it finish and confirm observations continue. Resume without reinstalling.
   Race account changes and challenges against verification and dispatch.
   Exercise timeouts, cancellation of one of two sibling fetches, lost responses
   without replay, owner-only recording access, eviction and alert deduplication.
4. **OpenAI Platform and Anthropic Console.** Validate the single-document
   assumption on both sites as each login becomes available. For each OpenAI account,
   read credits across origins. For Anthropic, discover organizations and read
   prepaid credits. Compare with AIQuota. Repeat after reload and pod restart.
   Leave the managed tab in the background through a real credential renewal,
   then verify a useful call, detection of session loss and recovery after login.
   Record any failure that requires another page. Test that the billing credential
   cannot evaluate JS. Verify all three scheduled reads after cutover.
5. **ChatGPT.** Exercise conversation pagination and an expired bearer through
   the real frontend. Check account continuity and recovery or a useful alert.
6. **Retirement.** Preserve the old browser profiles, captures and private
   research. Incompatible adapters stay under `x/` in Gaffer until ported
   or retired. SFPL printing remains a standalone tool.
