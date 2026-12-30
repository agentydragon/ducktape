# Attendant

Attendant runs Google Chrome Stable in a pod. Sign in through the remote desktop.
An enabled provider runs in its own tab, reports session health and serves
authenticated GET requests through that page.

All profiles share one Chrome instance and Xvfb desktop. Each **profile** has
its own persistent directory, cookies, site storage and extension settings. A **provider** supplies a site URL and JavaScript module. A
**connection** runs one provider in one profile. Connections in the same profile
share cookies, origin storage and sign-out effects. Use separate profiles for
separate logins to the same site.

See [rollout checks and open work](PLAN.md) and [provider boundaries](AGENTS.md).

## Sign in

1. Open [Attendant](https://attendant.allegedly.works/) and sign in with Authentik.
   Choose **Start Chrome** if stopped. Wait for **Chrome online** and
   **Attendant connected**. If prompted, choose **Open extension settings**.
   In remote Chrome, switch on **Allow User Scripts** for **Attendant browser**.
   This covers all providers in that profile. Attendant starts enabled providers
   automatically. Repeat for each new or reset profile.
2. Choose **Sign in** beside the connection, even if the provider is disabled.
   Attendant connects the desktop and opens a local page in a separate Chrome
   window. Check the destination, then click **Continue to** in that window
   to visit the site. Complete its sign-in flow, including any popups. If the
   site needs a security key, see [desktop security keys](webauthn/README.md).
3. Choose **Enable** if the provider is disabled. If its tab still shows the
   previous session, choose **Retry**. Look for **ready** and check the identity
   in the **Details** column if the provider reports one.
4. Save any unfinished work before choosing **Exit desktop**. Attendant closes
   all tabs except managed provider tabs, including login windows, popups and
   extension settings. Chrome keeps running with your saved sign-ins.

Closing the viewer tab or losing the connection stops [desktop access](desktop.py)
and security key forwarding immediately. Choose **Open desktop** within 30 seconds
to resume with the same tabs. After that, Attendant closes the extra tabs.

While connected, select a profile and provider above the desktop and choose **Open login
page** to open its local link. **Focus tab** brings its managed tab forward.
**New window** opens a blank window in the selected profile. **Open desktop**
reconnects without opening a login page. Only one viewer can connect at a time.
The profile selector targets commands. It does not hide other profiles' windows.

After 10 minutes without input in the desktop or its controls, Attendant
asks **Are you still there?** Choose **Stay connected** within one minute
to keep the desktop open. Otherwise the server disconnects that viewer
and stops forwarding security key requests, even if its tab is suspended.
The same tab cleanup as **Exit desktop** runs immediately. Dashboard and
provider sessions stay signed in.

## Browser and profile controls

| Control                                  | Effect                                                                                                      |
| ---------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| **Stop Chrome** / **Start Chrome**       | Close or start Chrome for every profile. A restart preserves only browser state Chrome saved to disk.       |
| **Pause requests** / **Resume requests** | Block or admit new proxy requests. Active reads can finish. The desktop and provider observations continue. |
| **Enable** / **Disable**                 | Maintain or retire one connection's managed tab. You can change the preference while Chrome is stopped.     |
| **Retry**                                | Replace the managed tab and install the provider again.                                                     |
| **Delete profile data**                  | Erase the local Chrome directory and disable every connection in the profile. Keep the running preference.  |

Start, stop and reset require all profiles to be idle with no viewer. **Delete profile data**
lists the connections before confirmation. It erases cookies, saved logins and
browsing history. The [supervisor](browser.py) saves the pending reset before
deletion and resumes it on restart. A failed reset keeps Chrome offline. Retry
from the same control. If running, Chrome restarts for every profile. Only the selected
profile starts empty. If stopped, Chrome stays stopped. Sign in again and enable the providers you want.

Pause requests and let active reads finish before switching accounts. Set
`account_id` on a connection to require a particular ID. A missing or different
ID then blocks reads. Without that setting the connection follows the current
session. Attendant ignores IDs learned by older versions and drops them on
the next preferences save. When a provider reports an ID, changing it during
a read invalidates that result.

## Run the image

Build `//attendant:image` or load it with `bb run //attendant:load`. Mount a
persistent state directory writable by UID 1000 and give each installation its
own directory. Only Attendant may launch Chrome with these profiles.
At startup, Attendant takes the directory lock and removes a leftover Chrome
lock symlink if the linked socket disappeared with the previous pod.
For enrolled profiles, Attendant waits for Chrome to accept window requests
on its own socket. If one extension stays disconnected, the other profiles
can still serve requests. Enrolling a new profile still requires its extension
to connect before shared Chrome starts.

The [Chrome launch settings](browser.py) disable [GPU acceleration](docs/chrome.md#graphics),
page speech synthesis and recognition, automatic speech model downloads
and Optimization Guide
predictions. Component security updates stay on. See the
[storage measurements](docs/chrome.md#speech-and-predictions) for existing profiles.

Keep profile names stable. The extension [remembers its name](webauthn/README.md#how-it-works)
and refuses to change it when a directory moves. If you renamed a profile,
restore its original name and directory before restarting.

Mount the configuration, provider modules and token files
read-only. Provide a writable `/tmp` for the extension and runtime files. Run
with an init process to reap browser descendants and support Chrome's sandbox.

```sh
--state-dir /data --config /config/attendant.yaml --owner-token-file /secrets/owner
```

Use a distinct random bearer token of at least 32 visible ASCII characters
without spaces for each role. Each file contains one token with an optional
trailing newline. Restart to reload configuration, modules and tokens.

The service listens on loopback port 8080 by default. Use `--host 0.0.0.0` only
on a trusted network and terminate TLS before forwarding remote requests.
Visit `/` and enter the owner token or configure Authentik.

### Configuration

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
and `timeout_seconds: 30`. Saved provider toggles take precedence over the
configured default. The running preference and request pause also persist
across service restarts.

To change the shared desktop's idle and response times, set positive
`desktop_timeout.idle_seconds` and `desktop_timeout.confirmation_seconds`
at the top level of the YAML file. The defaults are 600 and 60 seconds.

### Optional Authentik login

Pass `--owner-origin https://attendant.example` to use the dashboard without
sharing the owner token with a browser. Configure the OIDC issuer, client ID,
client secret, session secret and exact owner subject using
`ATTENDANT_ISSUER`, `ATTENDANT_CLIENT_ID`, `ATTENDANT_CLIENT_SECRET`,
`ATTENDANT_SESSION_SECRET` and `ATTENDANT_ALLOWED_SUBJECT`. Register
`/auth/callback` on that origin. Expose only the dashboard, its assets,
`/auth` routes and `/owner` routes through the TLS gateway.

After Authentik verifies the owner, each browser gets a separate dashboard
session for 30 days from sign-in. Activity does not extend it. Signing out
or signing in again revokes that browser's previous session and closes its
attached desktops. Other browsers stay signed in. A restart disconnects
live desktops, but the dashboard session and platform logins survive.

Attendant stores the issuer, owner subject, absolute expiry and a keyed
digest of each random session cookie in `/data/owner-sessions.sqlite3`.
Override `ATTENDANT_OWNER_SESSION_DB` to use a different path. Its parent
directory must be persistent, writable by UID 1000 and outside every
Chrome profile. Run a single server per database. It restores sessions at
startup and checks them in memory.

Authentik checks access at login. Signing out of Authentik or disabling the
user there does not revoke an existing dashboard session. To revoke all
devices, rotate `ATTENDANT_SESSION_SECRET` and restart Attendant.

## Compatibility

- **Runs:** the `attendant` namespace, one Pod.
- **Cut:** `on rollout`.
- **Keep:** every profile's browser data, preferences and extension signing key.

## Owner API

Use the owner bearer on the private service. The Authentik dashboard uses
the same controls under `/owner` with its session cookie. Protect both as
full access to every profile, including deletion.

- `GET /browser` reports desired state (`running`), availability (`ready`) and desktop use (`viewing`).
- `POST /browser/{start,stop,desktop}` controls the shared browser. The desktop action returns a single-use ticket valid
  for 20 seconds. Present it as the WebSocket subprotocol on `/browser/desktop`.
  Send the text frame `exit` to release the desktop immediately.
- `GET /profiles` reports each extension's connectivity (`controllerConnected`), user-script permission
  (`userScriptsAllowed`, null until checked), request state (`paused`, `busy`) and reset progress
  (`resetting`, `resetFailed`).
- `GET /connections` reports each connection's profile, enabled preference,
  session state, display metadata, observed account and expected account.
- `POST /profiles/{profile}/{pause,resume,window,settings,reset}` takes no body.
  **A direct reset request erases that profile's data without a second confirmation.**
- `POST /connections/{name}/{enable,disable,retry,login,focus}` takes no body.
  The login action opens the local link in Chrome. The dashboard separately
  requests a desktop ticket when needed.

Keep `GET /healthz` and `GET /metrics` private. Both are unauthenticated.
A deliberately stopped browser does not make the service unhealthy. For
individual sessions check `attendant_connection_ready` and for request
outcomes check `attendant_reads_total`. Prometheus exposes extension connectivity and tab counts by profile.
Browser state, restarts, startup time, uptime, memory and CPU are global. Summed process RSS counts shared pages more than
once. CPU sampling can miss short-lived processes.

## Delegate reads through the managed page

Pass `--fetch-token-file /secrets/fetch` to enable `GET /proxy/{name}/{path}`
on the private service. Only the fetch token grants access. Without that
file argument the route is disabled.

**The fetch token grants GET access to every connection and path.** Keep it
private to a trusted gateway that enforces the caller's permitted connections
and paths. The proxy accepts simple unescaped path segments and rejects
dot segments and redirects. Queries are off by default. Set `allow_query: true`
on a connection to forward URL-encoded queries, preserving parameter order,
repeated keys and encoded cursors. The gateway must authorize the full request
target, including any query. The path starts at the root of the configured
API origin. For example, `/proxy/shop/api/items` in the configuration
above requests `https://shop.example/api/items`.

Attendant queues reads per profile. The [page adapter](webauthn/page.js) checks
the latest session state and account before dispatch. The [connection](connection.py)
checks readiness again and rejects a different generation, document or account.
The page uses Fetch's default same-origin cookie policy. A provider can supply
application authorization or opt into cross-origin cookies when the API
supports them. Caller headers and bodies stay out of the browser. The proxy returns the upstream
status, Content-Type and body bytes, including error bodies. The page limits
the body to 3 MiB. Browser cookie and CORS rules apply. A timeout or lost
connection can leave the outcome unknown. Attendant does not replay the read.

### Cluster access

The public gateway exposes the dashboard and desktop. The private owner API
uses `platforms.attendant.svc:8080` with `platforms-owner`. The quota dashboard
uses `billing.attendant.svc:8081` with `platforms-billing`. The
[nginx sidecar](../cluster/cdk8s/attendant-nginx.conf.template) checks the
original method and target against the billing allowlist before supplying
`platforms-fetch`. Only the sidecar and Attendant need this fetch token.

**Resetting `openai-main` clears both OpenAI Platform and ChatGPT logins.**
Both connections start disabled unless a saved preference overrides the default.
Sign in before enabling them and verify each identity.

The [deployment](../cluster/cdk8s/attendant.py) generates `attendant.yaml`
and mounts provider JavaScript from a separate image. Chrome could not start its
[sandbox under the current pod settings](docs/chrome.md#sandbox). It runs
with `--no-sandbox` in a nonroot pod with
its own user namespace, runtime-default seccomp, no capabilities or service
account token, and a read-only root filesystem. Treat all profiles in the pod as one
trust boundary. A compromised renderer could access every profile.

## Write a provider

Default-export an async `install({ signal })` matching [`Install`](provider.ts)
from `//attendant:provider`. Compile and type-check TypeScript at build time.
Bundle each entry point as browser-targeted CommonJS with a default export
(`esbuild provider.js --bundle --platform=browser --format=cjs`). Mount the
self-contained result at the configured `module` path. Keep each serialized
configuration message below Chrome's 1 MiB native messaging limit.
Keep platform URLs in configuration, site-specific behavior in providers,
caller grants at the gateway and response interpretation in consumers.

### Managed documents

Attendant sends the mounted bundle to the [shared extension](webauthn/README.md#how-it-works)
over native messaging when it configures an enabled connection. Provider code
stays outside the extension. Chrome's [userScripts.execute](https://developer.chrome.com/docs/extensions/reference/api/userScripts#method-execute)
installs it with the [page adapter](webauthn/page.js). Turning off **Allow User Scripts**
retires managed tabs and puts enabled connections in `permission_required`.
The desktop, sign-in links and local security key remain available.
The [controller](webauthn/controller.js) accepts commands only over Chrome's
private native port. It targets the committed document ID in the page's `MAIN`
world so a provider can use the site's client. Treat page results as untrusted data.

- Install only in a managed tab's top-level document on the exact app origin.
  Navigation within that document keeps the observer. A new document retires
  prior observations. Owner windows and subframes receive no provider code.
  A different origin reports `sign_in_needed`.
- Closing an enabled tab recreates it. Retry rebuilds that connection's tab.
  A controller reconnect rebuilds enabled tabs.
- At startup, after provider changes outside desktop use and when the desktop
  returns to Attendant, the extension keeps one tab per enabled connection
  with script permission. It tracks tab IDs so a login window on the same site
  can close without reloading a managed document. With no managed tabs it
  leaves one blank tab to keep Chrome running.

### Session observations

An observation may include `metadata`, a JSON object such as
`{"game":{"level":7}}`. The **Details** column shows this JSON inline in a
read-only editor. Details are current until the next observation
or a tab change. They stay out of profile preferences, metrics and access
decisions. Never put secrets in display metadata.

Verify access and serve reads from the same document. HTTP success alone does
not prove a login. Denial on one organization alone does not establish session loss.
Return an async `observeSession()` iterable. Yield the current state promptly,
then use site events or polling to report changes. When reporting `ready`,
a provider for a site with accounts can use `accountId`
for optional identity checks and include any display details in `metadata`.
The other observations are `sign_in_needed`,
`challenge_required` and `upstream_unavailable`. Override `fetch(request)`
when the application needs its own client. Otherwise Attendant uses
`window.fetch`. Honor the installation signal for observers and the individual
request signal (installation lifetime plus deadline) for each read. Preserve
HTTP errors as responses.

[The example](example.ts) shares a site client between observation and
requests. Run `bbr test //attendant:example_test //attendant:test_image` to
exercise the provider and the packaged browser against a synthetic site.
