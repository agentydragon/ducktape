# Attendant v0 — delegate requests through a signed-in web application

**Proposal.** Sign in once through a remote desktop. Attendant runs the real frontend in a
dedicated tab and lets trusted callers use its authenticated API. Notify the owner when the
site needs attention. Measure success by how often the owner has to intervene and whether
the intended API calls still work after a restart or token expiry.

Start fresh in both repositories. Keep the existing services running until their consumers
can switch. The first test is reading OpenAI Platform credits for two accounts and Anthropic
Console credits. ChatGPT conversation history follows.

## Who owns the browser?

One service in one pod. Give each active **profile** its own Chromium process, private
persistent user data directory, virtual display and exclusive writer. A **connection** names
a platform in a profile. A profile can host several connections. A connection owns one
application tab while active. Launch headed Chromium on the virtual display even when
unattended. This lets us hand over a running login session without switching browser modes.

| Connection        | Profile     | First useful request                         |
| ----------------- | ----------- | -------------------------------------------- |
| `openai`          | `primary`   | Read dashboard credit grants                 |
| `openai-alt`      | `alternate` | Read the other account's grants              |
| `anthropic`       | `primary`   | List organizations and read prepaid credits  |
| `chatgpt` (later) | `primary`   | List conversations and page through messages |

### Two workspaces, one display

Use a normal remote desktop with a window manager. Prototype this layout on RBE before
committing to a particular window manager. Chromium only needs one display per process.

```text
primary profile, one running Chromium on one virtual display
  managed workspace    [OpenAI dashboard] [Anthropic Console]
  owner workspace      [sign-in window] → [identity provider popup] → [callback]
```

The desktop switches to the owner workspace for sign-in. Preserve the actual site flow,
including same-tab redirects, new tabs, new windows, native dialogs and popup callbacks to
their opener. Keep child windows with their parent. Test focus stealing and background
throttling. Avoid implementing a page viewer that has to reconstruct the browser's UI.

**Workspaces keep the two sets of windows apart.** The trusted owner has the whole desktop
and can switch workspaces. The two sides have separate pages, JS heaps and back stacks.
Cookies, origin storage, service workers, SSO and logout effects still cross windows.
Use different profiles for independent identities or availability. Never run two browsers
against the same directory.

### Sign in without losing the running application

1. **Open sign-in.** Stop admitting work for that profile. Drain in-flight calls and pause
   adapter timers before admitting the viewer. Persist the pause across restarts. Leave
   managed tabs alive. Open a separate owner window without a managed opener. Never inject
   integration code into that window or its descendants. Other profiles keep serving.
2. **Interact.** The owner navigates freely. The site's own JS still runs in background
   tabs and can observe login changes. Treat cached authentication as stale across the
   profile. A dropped viewer revokes input and leaves the profile paused. Reconnect to the
   same windows while Chromium lives. Show a Resume control outside the desktop.
3. **Resume.** Disconnect the viewer, close the temporary owner windows and return to the
   managed workspace. Clear the persisted pause after owner interaction ends. Recheck each
   managed tab independently using fresh evidence of the current account. Reuse a healthy
   tab in place. If it missed the login, reload that tab and check again. An old in-memory
   bearer alone cannot prove the current account. Block mismatches or ambiguous identity.
   A failed Anthropic check needn't block OpenAI.
4. **Recover.** Track the exact page handles Attendant created. Never adopt a tab by URL
   or focus. If a managed tab closes, crashes or strays off origin, stop dispatch and
   rebuild that connection from its configured URL when automation resumes. After process
   restart discard restored pages and rebuild once per connection. Respect a saved pause
   even if the interrupted login must start over. Verify before serving requests.

A login held only in a tab's memory may never reach its sibling. Prove the transfer with a
real API read. If it fails, report which application needs an adapter. Never silently take
over an owner page or copy the live profile. If workspace placement proves unreliable,
keep separate windows on one desktop and surface any interference in the prototype review.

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

`attendant.fetch` resolves the platform's API base and applies its JS adapter. Callers can
also use the page directly. Browser origin and CORS rules still apply. Pass arguments as
data. Serialize operations per profile initially. Reject a busy or paused profile before
dispatch. Give each call a deadline and response size limit. On tab loss, timeout or
disconnect after dispatch, treat effects as unknown. Never replay automatically. Retire a
wedged tab before accepting more work and recheck the connection.

**Treat the bearer as control of every signed-in account.** Code can change data, read
sensitive responses and send data elsewhere. Keep evaluation on a private listener,
accessible only to trusted operators and development clients. Authenticate outside the
page. Keep the bearer, browser debugging socket and host APIs out of page JS. The owner
desktop uses authenticated owner access. Don't give the evaluation bearer to AIQuota or
ordinary agents. No per-route grant system in v0.

For AIQuota cutover, add a narrow HTTP entry point with its own credential for the existing
[billing reads](../cluster/cdk8s/platform_sessions/config.py). Reuse the same in-page fetch
path. Keep the [two OpenAI account URLs and Anthropic URL](../cluster/cdk8s/aiquota.py)
independently configurable. Only the billing interface needs to support these clients.
Defer general agent delegation until a specific consumer needs it.

## What a platform author supplies

Ducktape owns the browser, handoff, JS execution, recording, status and notifications.
Gaffer-private owns the application URL, API base, verification rule, optional JS and
API notes for future agents. An author can work offline from a HAR or JS dump. No endpoint
discovery UI, HAR importer or business schema in the runtime.

- Default to the page's `fetch` with browser-managed credentials. A successful application
  bootstrap can supply a verification signal. Otherwise define a cheap authenticated read
  and what constitutes success. A login redirect or a sign-in page served as HTTP 200
  cannot pass.
- For application-managed headers, observe matching frontend requests from the managed
  tab. Scope each rule to its source, destination and header names. Keep values in memory
  for that connection and document lifetime. Invalidate them on navigation, handoff or
  failed authentication. Reacquire them through the frontend. Never replay a recording.
- Optional JS can wrap fetch, call the application's own client, inspect sign-in state or
  install a document observer, such as a handler for one known idle prompt. Install once
  per managed document at a configured application origin. Tear down on navigation and
  surface hook failures. Leave login pages and identity-provider popups alone.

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
   a popup returning to its opener, owner navigation,
   dropped viewer, resume, account switch and process restart in both modes. Prove a healthy
   managed tab keeps its JS state over a viewer session, navigation in an owner tab cannot
   retarget automation, and an account change invalidates stale headers. Check focus,
   background renewal, second-profile availability and tab counts after repeated handoffs.
2. **Debug API.** Test real page JS, cross-origin API calls, header rotation, stalled calls,
   lost responses without replay, notification deduplication and recording eviction. Prove
   the desktop and recordings require owner access.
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
