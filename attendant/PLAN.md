# Attendant design and rollout

## Goals

Sign in through the site's own frontend. Let a trusted client make a useful
authenticated request after the viewer disconnects, after a browser restart
and through credential renewal. Show the owner when a login needs attention.
Measure success by how often the owner must intervene and whether clients
still get the right account's data.

Keep the service [provider-independent](AGENTS.md). Adding a site should take
a JavaScript module and deployment configuration. The provider owns session
checks and application authentication. The gateway owns caller permissions.
Consumers own API descriptions, schemas and interpretation. Organization
membership and access stay with the platform.

## Current design

See the [operator guide](README.md) for configuration, controls and HTTP routes.

### A browser for each login boundary

Each running profile has one headed Chrome Stable process on its own Xvfb
display. The supervisor holds the profile directory lock for the service's
lifetime. Providers can share that browser and its cookies. A second profile
costs another browser and display but lets two accounts use the same site
independently. All profiles in this pod share a security boundary.

The owner and providers use separate windows or tabs in the same browser.
That keeps the frontend alive through interactive sign-in, including redirects
and popups. A viewer attaches to the existing display. Only an attached viewer
needs x11vnc. Switching between a headless browser and an interactive browser
would require a handoff of the profile directory and discard live page state.

**Sign in** opens a local link in a new window. The owner follows it inside
Chrome. Changes to cookies and site storage affect every window in the
profile, while JavaScript state stays with the document. A provider may need
**Retry** to see a new login. Owner interaction and reads can run concurrently.
Pause requests before changing accounts. Connections follow the current
session unless the operator sets `account_id` in YAML. Display metadata is
independent of this check. Attendant never learns a binding from a login.

### One installation per managed document

At service startup Attendant reads the configured provider modules from a
separate mount. It uses esbuild to bundle each one with a page adapter and
packs a single Chrome extension. Each browser connects the extension to
Attendant through native messaging on its own Unix socket. The same port
supports [optional security key forwarding](webauthn/README.md) for a live
viewer. Closing the viewer ends forwarding and leaves browser control running.

The extension tracks the IDs of tabs it creates. It watches top-level
navigation commits with `chrome.webNavigation` and checks the exact configured
app origin. It targets the committed document ID with `chrome.scripting` in
the `MAIN` world so the provider can use the application's own client.
The host page can influence this code and its results. The extension treats
results as data and accepts control commands only over the native port.

| Event                             | Effect                                                                                            |
| --------------------------------- | ------------------------------------------------------------------------------------------------- |
| Enable a connection               | Open a managed tab when the profile and controller are available.                                 |
| Reload or replace the document    | Retire previous observations. Install afresh on the app origin.                                   |
| Redirect to another origin        | Report `sign_in_needed`. Leave the site to the owner.                                             |
| Navigate within the same document | The provider keeps observing the site.                                                            |
| Close a managed tab               | Recreate it while enabled.                                                                        |
| Retry or reconnect the controller | Rebuild enabled tabs. Preserve owner windows and tabs redirected to other origins.                |
| Disable a connection              | Stop admitting reads and retire its managed tab. Keep the browser login.                          |
| Stop a profile                    | Close the browser and display. Retain saved data and provider preferences.                        |
| Reset a profile                   | Disable its connections, stop Chrome and erase local browser data. Retain the running preference. |

Start, stop and reset require an idle profile with no viewer. The service
persists a pending reset before deletion. A failed deletion keeps the browser
offline until the reset succeeds.

### Session health and reads

The [provider interface](provider.ts) assumes one top-level document can
both verify access and make useful requests. The installer returns an async
stream of observations and an optional authenticated fetch implementation.
Observe changes from site events or polling. A successful HTTP status alone
is insufficient evidence of a login. Distinguish an account mismatch,
a sign-in prompt, a challenge, an outage and a broken integration. A denied
organization billing request alone does not establish session loss.

The service queues GET requests per profile. It checks readiness, the current
connection generation, document and account. The page checks the latest
observation before dispatch and uses the provider's fetch implementation or
credentialed browser fetch. The installation signal covers the lifetime of
the document. Each request has its own signal combining that lifetime with
a deadline. A timeout cannot undo work that already reached the site.
Attendant rejects stale results and does not replay a lost request.

## Rollout checks

These checks define what to validate during rollout. The [image test](test_image.py)
and [security key test](webauthn/test_forwarding.py) exercise synthetic sites.
Actual logins and credential renewal need separate verification.

1. Exercise redirects, popups, reconnecting the viewer and concurrent reads.
   Verify that navigating or replacing a managed document prevents stale
   observations and results from reaching a caller. Check a real security key
   with a compatible viewer when a site prompts for it.
2. Restart with one profile stopped and another paused. Check preferences,
   configured account checks and isolation. Test destructive reset on synthetic profiles only,
   including failed deletion, retry and a restart during deletion.
3. For the [configured connections](../cluster/cdk8s/attendant.py), compare
   `openai` and `openai-alt` credit grants and `anthropic` organization
   balances with the respective billing pages. Verify all three scheduled
   reads in the quota dashboard. Check the billing gateway denies other paths.
4. Repeat after a pod restart and real credential renewal with tabs in the
   background. Check session loss and recovery after sign-in. Record any
   operation that requires more than one managed document.

## Future work

- Check whether useful API requests reveal expired sessions early enough to
  reduce provider polling. Keep detection for idle accounts.
- Add a timestamped last success and failure, an actionable notification on
  transition to an owner problem and automatic resolution after verification.
- Consider owner-only diagnostic recordings of provider traffic. An initial
  proposal keeps unredacted requests and responses for at most 24 hours or
  256 MiB per profile, whichever comes first. Exclude owner windows and login
  flows, separate recordings from logs and metrics, mark truncation and
  provide deletion. Recordings can contain reusable credentials.
- Verify live ChatGPT pagination and session renewal alongside OpenAI Platform
  on `openai-main`. Sign in before enabling ChatGPT and check both identities.
  Resetting the shared profile clears both logins.
- Revisit local session import only if a login warrants the platform-specific work. Keep
  incompatible adapters under `x/` in Gaffer until ported or retired.
