# Attendant v0 — delegate requests through a signed-in web application

**Proposal.** Sign in once through a remote browser. Attendant runs the real frontend in a
dedicated tab and lets trusted callers use its authenticated API. Notify the owner when the
site needs attention. Measure success by how often the owner has to intervene and whether
the intended API calls still work after a restart or token expiry.

Start fresh in both repositories. Keep the existing services running until their consumers
can switch. The first test is reading OpenAI Platform credits for two accounts and Anthropic
Console credits. ChatGPT conversation history follows.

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

One service in one pod. Give each active **profile** its own Chromium process, private
persistent user data directory and exclusive writer. A **connection** names
a platform in a profile. A profile can host several connections. A connection owns one
application page while active. Give headed sessions a virtual display.

| Connection        | Profile     | First useful request                         |
| ----------------- | ----------- | -------------------------------------------- |
| `openai`          | `primary`   | Read dashboard credit grants                 |
| `openai-alt`      | `alternate` | Read the other account's grants              |
| `anthropic`       | `primary`   | List organizations and read prepaid credits  |
| `chatgpt` (later) | `primary`   | List conversations and page through messages |

## How should interactive sign-in coexist with managed pages?

**Open decision.** Prefer headless managed pages when the login flow and ongoing access
work equally well. Prefer keeping the proxy available while the owner uses the browser.
A temporary lock on the active profile is acceptable. Keep other profiles available.
Opening an owner session should preserve healthy application tabs where feasible.

### What Chrome constrains

- **No per-window `$DISPLAY` on X11.** [Chromium's Linux notes](https://chromium.googlesource.com/chromium/src/+/main/docs/user_data_dir.md)
  rule out splitting one instance across X displays. Concurrent instances also need
  distinct user data directories. Two windows on one display can use different window-manager
  workspaces. Chromium warns about D-Bus interference across display sessions for one
  Linux user. Test simultaneous profiles or give each its own OS session.
- [Chrome Headless](https://developer.chrome.com/docs/automation-and-testing/headless)
  is a launch mode. Its windows have no visible UI. Plan for a browser restart to switch
  modes. A hidden page inside a headed browser is a separate option.
- **Separate pages still share account state.** Cookies, origin storage,
  service workers and logout effects can cross windows. A fresh top-level page has its
  own [session storage](https://developer.mozilla.org/en-US/docs/Web/API/Window/sessionStorage),
  potentially initialized from its opener. Create the owner window independently, then
  preserve opener relationships within the site's own sign-in flow. A token held only in
  one page's memory may never reach a sibling. Prove access from the managed page.
- [Chrome can freeze or discard background pages](https://developer.chrome.com/docs/web-platform/page-lifecycle-api).
  Check renewal and fetch completion under real background conditions. Keeping a tab
  open alone cannot guarantee its timers run.

### Options to compare

| Approach                                  | Interactive sign-in                                                                                                            | Cost and uncertainty                                                                                                                       |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Headless throughout                       | Stream the owner page and route input to it. Follow newly opened login targets and return focus to the opener.                 | Preserves managed pages. The viewer has to handle multi-window flows. Test native prompts, MFA and popup closure.                          |
| Headless normally, headed during takeover | Drain work, shut down cleanly, open the same directory in headed Chrome on a virtual desktop. Reverse this on Resume.          | Full browser UI and simple viewer. Requires a profile lock and loses in-memory state twice. Test whether the login survives both switches. |
| Headed with hidden managed pages          | Give the owner a normal Chrome desktop. Create managed pages outside the tab strip through the Chrome DevTools Protocol (CDP). | Keeps native UI and potentially live managed pages without workspace routing. Experimental, requires a persistent controller.              |
| Headed with separate windows              | One virtual display, ordinary Chrome windows for owner and automation. Optionally put them on separate workspaces.             | Simple baseline. A desktop owner can switch windows. Check focus stealing, popup placement and accidental interference.                    |

For the third option, [CDP's `Target.createTarget`](https://chromedevtools.github.io/devtools-protocol/tot/Target/#method-createTarget)
supports experimental `hidden: true` with `background: true`. The target lives only as long
as the creating protocol session. [Chromium checks remote debugging and browser context](https://github.com/chromium/chromium/blob/main/content/browser/devtools/protocol/target_handler.cc#L1472-L1515).
Keep the controller independent of the viewer connection. Test the shipped browser and
driver for persistent-profile access, diagnostic recording, script injection and recovery
after controller loss. This option still runs a headed browser.

Compare the options on the same cross-origin redirect, popup callback and reconnect
fixture, then on actual OpenAI and Anthropic sign-ins. Include a Google-style new-window
flow, browser dialogs, a slow viewer link, application renewal and a billing read after
Resume. Record which steps required owner intervention. Use the simplest option that
supports the real sign-ins and dependable unattended calls. No layout is selected yet.

### Can requests continue during sign-in?

Window placement and request admission are separate decisions. A hidden managed page can
still send a request with cookies the owner just changed.

- **Concurrent use preferred.** Keep serving independent profiles. Within a shared profile,
  test whether the adapter can bind a request to the intended account even if the owner
  switches accounts between verification and dispatch. A previous identity check or
  separate window cannot establish this. Consider independent connections first. Shared
  SSO may link two sites. Arbitrary JS can span multiple requests and change shared state.
- **Exclusive takeover is acceptable.** For unconstrained JS or uncertain account binding,
  stop admitting work for the affected profile, drain active calls and pause maintenance
  before giving the owner input. Report busy before dispatch. The frontend itself can still
  run. A lock does not require closing healthy tabs. Persist the pause for reconnect.
- **Resume.** Revoke viewer input, retire temporary login pages and recreate each affected
  provider in place. Recheck the current account from each managed page.
  An old bearer may still work after switching accounts. Reuse a healthy page, reload a
  stale one and block ambiguous or changed identities. A dropped viewer can reconnect to
  a surviving login flow. Never resume a locked profile just because the socket closed.

Track managed pages by handles Attendant created. Never adopt a page by URL or focus.
Keep hooks off owner pages and login popups. Rebuild missing pages from configuration
after a crash or restart, respecting any persisted pause. Verify before resuming service.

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
a browser `Request` and calls the provider's `fetch`. The response stays in the page until
the caller selects what to return. Trusted evaluation code can also use the page directly.
Browser origin and CORS rules still apply. Pass arguments as
data. Serialize operations per profile initially. Reject a busy or paused profile before
dispatch. Give each call a deadline and response size limit. On tab loss, timeout or
disconnect after dispatch, treat effects as unknown. Never replay automatically. Retire a
wedged tab before accepting more work and recheck the connection.

**Treat the bearer as control of every signed-in account.** Code can change data, read
sensitive responses and send data elsewhere. Keep evaluation on a private listener,
accessible only to trusted operators and development clients. Authenticate outside the
page. Keep the bearer, browser debugging socket and host APIs out of page JS. The viewer
requires authenticated owner access. Don't give the evaluation bearer to AIQuota or
ordinary agents. No per-route grant system in v0.

For AIQuota cutover, add a narrow HTTP entry point with its own credential for the existing
[billing reads](../cluster/cdk8s/platform_sessions/config.py). Reuse the same in-page fetch
path. Keep the [two OpenAI account URLs and Anthropic URL](../cluster/cdk8s/aiquota.py)
independently configurable. Only the billing interface needs to support these clients.
Defer general agent delegation until a specific consumer needs it.

### Optional CDP WebSocket API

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
profile with `404` and a conflicting viewer or debugger with `409`. Pause new work
and drain active calls on that profile before accepting. If attachment fails, release
the pause. After `101`, relay native CDP messages in both directions. Clients can use
`Target.getTargets` and attach to pages without an Attendant SDK or local helper.

**Browser-wide authority.** A debugger can affect sibling tabs and
[access session credentials](https://developer.chrome.com/blog/remote-debugging-port).
Selecting a target does not restrict authority. Neither the evaluation bearer nor the
billing credential opens a tunnel. Keep Chrome's debugging socket private.

Give the debugger a separate upstream connection from Attendant's controller. Close
both ends of the tunnel on disconnect, expiry or owner revocation. Check page health
and account identity before resuming. Recover a paused or missing page if necessary.
Closing the tunnel cannot undo debugger actions.

## JavaScript provider interface

A provider module exports a plain object matching [`Provider`](provider.ts). Only
`checkSession` is required. Gaffer-private supplies the application URL, API base,
module and API notes. Plain JavaScript works. [The TypeScript example](example.ts)
demonstrates all three methods against a fictional site.

### How does a page ask for attention?

Install the optional `watch(requestCheck)` once in the managed document's main JS
world, then run an initial check so we see an already-open dialog. A watcher can
subscribe to an application event or observe a particular DOM transition. On a change,
call `requestCheck()`. For example, when a challenge appears, `checkSession` can see
it in the DOM and immediately return `challenge_required` without a network request.
A watcher can also handle a known idle prompt locally. A click alone proves nothing
about the login.

Attendant schedules the check as soon as the profile is available. Coalesce bursts
and rate-limit repeated hints. If a hint arrives during a check, discard that check's
stale result and run one follow-up. Keep the last verified observation and mark it
stale until rechecked. Never clear an alert, authorize a call or notify the owner
based on a hint alone. Keep low-frequency checks for sites without events and for
missed changes. A site-specific watcher never needs a polling loop.

### How do checks and requests authenticate?

- **Check.** `checkSession({ fetch, signal })` inspects the frontend or makes a cheap
  authenticated read. Its `fetch(path, init)` uses the connection's API base and
  the same authentication path as `attendant.fetch`. A login page served as HTTP
  200 fails verification. Return an account ID when available. Unexpected response
  shapes or missing client APIs surface as integration failures.
- **Fetch.** By default Attendant uses `window.fetch` with credentials included for
  the configured API origin. A provider can implement `fetch(request)` to forward
  the browser `Request` to the current site client or add application authentication.
  Preserve the request signal, HTTP status and body. A thrown exception reports an
  execution failure. The hook is the final transport and must avoid calling
  `attendant.fetch` recursively. A check's own read does not trigger another check.
  Page JS cannot assume access to a token held in a private closure. Report a blocked
  integration if no usable in-page path exists. Requests must work with diagnostic
  recording disabled.

### Who decides when to retry?

Both `checkSession` and `fetch` return promises. Attendant invokes each once per
operation. A provider that knows a verification read is safe to repeat can retry
it within the same check. For example, a site can briefly return 503 while it
renews a session. Keep the attempt limit and delays in that provider's configuration.
Default to one attempt. A shared helper can handle abortable waits. The provider
decides which failures qualify. Report a login prompt or challenge immediately.

All attempts share one deadline. Once a check finishes, Attendant schedules the
next observation and backs off during outages. An ordinary caller request gets
one dispatch, even if the provider would retry a similar read during verification.

### What gets cancelled?

Attendant owns an installation per managed document on an allowed application
origin. Each check and evaluation has its own deadline and cancellation. The host
combines the installation lifetime, operation cancellation and any caller signal
before handing a `Request` to the transport. A check's helper does this automatically.
Use `context.signal` for other work within the check. Cancelling one request leaves
its siblings and watcher alone. Cancelling the check stops all of its requests.
Cancellation is cooperative and cannot undo a dispatched request.

Before exclusive takeover or replacement, invalidate the installation, abort its
work and invoke the cleanup function returned by `watch` once. On navigation the old
document can disappear before cleanup runs. Ignore callbacks and late results from
retired installations in either case. Install afresh on Resume. Never install on
owner pages or identity-provider popups.

Let the frontend renew its own credentials. Verify the intended account where the site
exposes a stable identity. Require explicit owner confirmation to change that binding.
Keep organizations under the site's permission model. Callers may select any organization
the signed-in account can access. An organization denying billing access does not prove logout.

## When the owner needs to act

Show profile availability, last verified account check, last successful useful request,
latest failure and next action separately. Status reads use stored observations. Use
ordinary traffic when it proves access, then a low-frequency check when idle. Back off on
outages. Notify once on transition to sign-in, challenge or account mismatch with a link
to the affected profile. Clear the alert after verification. Distinguish integration
failures from login problems. Keep the profile and last success through failed checks.

Record unredacted browser HTTP requests and responses by default, including headers and
available bodies. Proposed initial bounds per profile are 24 hours and 256 MiB, evicting
oldest first. Mark missing or truncated bodies. Store privately, separate from logs and
metrics. Offer owner-only HAR export. Pause capture before interactive sign-in by default.
Explicit opt-in during sign-in can capture passwords and MFA. Even ordinary recordings can
contain reusable credentials. Show capture state and provide a delete control.

## Delivery and acceptance

1. **Browser and handoff.** On RBE exercise a synthetic cross-origin login with redirects,
   a popup returning to its opener, owner navigation, dropped viewer, resume, account
   switch and process restart. Verify the state that survives each option. Race account
   changes against a proxy call. Require the original account or a refusal before dispatch.
   Check that repeated handoffs do not accumulate tabs or interrupt a second profile.
2. **Debug API.** Exercise cookie-only fetch and a provider using a rotating application
   client with recording disabled. Check cross-origin reads, listener cleanup on Resume,
   stalled calls, lost responses without replay and notification deduplication. Trigger a
   challenge during an in-flight successful check and verify one fresh check wins. Cancel
   one of two sibling fetches and verify the other completes. Retire the installation
   and verify late hints and results are ignored. Cancel a check during retry backoff
   and verify no further read occurs. Test recording eviction and
   owner-only viewer and recording access. Connect directly with Playwright over CDP,
   verify denial with an evaluation bearer, attach to a running page, revoke access
   mid-session and confirm a subsequent provider read works without a fresh login.
3. **Billing.** Sign in afresh. For each OpenAI account prove the dashboard frontend can
   authorize a cross-origin credit read from a fresh managed tab. For Anthropic prove
   organization discovery and a permitted credit read. Compare each with AIQuota, repeat
   after a pod restart, and observe a real credential renewal before claiming unattended
   renewal. Record unresolved limits per platform. Verify the restricted billing credential
   cannot evaluate JS. Switch AIQuota and check its next scheduled poll for all three.
4. **ChatGPT.** Exercise conversation pagination and an expired bearer through the real
   frontend. Check account continuity and demonstrate recovery or a useful owner alert.
5. **Retirement.** Inventory remaining callers in both repos. Migrate or explicitly retire
   each before removing the old services, credentials and code. Keep rollback available
   through verified cutover. Preserve API research and private data. Defer Thrive, Blue
   Shield and both Quest applications. SFPL printing remains a standalone tool.
