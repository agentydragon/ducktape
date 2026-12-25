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
driver for persistent-profile access, network observation, script injection and recovery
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
- **Resume.** Revoke viewer input, retire temporary login pages and invalidate observed
  authentication headers. Recheck each affected managed page against the current account.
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

`attendant.fetch` resolves the platform's API base and applies its JS adapter. Callers can
also use the page directly. Browser origin and CORS rules still apply. Pass arguments as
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
   a popup returning to its opener, owner navigation, dropped viewer, resume, account
   switch and process restart. Verify the state that survives each option. Race account
   changes against a proxy call. Require the original account or a refusal before dispatch.
   Check that repeated handoffs do not accumulate tabs or interrupt a second profile.
2. **Debug API.** Test real page JS, cross-origin API calls, header rotation, stalled calls,
   lost responses without replay, notification deduplication and recording eviction. Prove
   the viewer and recordings require owner access.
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
