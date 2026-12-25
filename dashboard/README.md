# Personal dashboard

[Overview](https://dashboard.allegedly.works/) puts AI subscription quotas and spending
on one page. Open [Quotas](https://dashboard.allegedly.works/quotas) for account details
or [Spending](https://dashboard.allegedly.works/spending) for the full finance dashboard.

## Components

| Component                 | Responsibility                                                                                        |
| ------------------------- | ----------------------------------------------------------------------------------------------------- |
| [Cluster server](server/) | Authenticates requests and serves the web bundle and both APIs.                                       |
| [Web frontend](frontend/) | Owns browser navigation, session checks and the two subscriptions.                                    |
| [User daemon](daemon/)    | Runs as `dashboard.service` on each machine. Connects to the cluster, writes caches and serves D-Bus. |
| [CLI](cli/)               | Reads D-Bus or the caches. With a machine token, reads the permitted API directly.                    |
| [GNOME extension](gnome/) | Renders the two panel buttons and menus from the same D-Bus session.                                  |

The server and daemon share the [source health contract](health.py). The
[session interfaces](dbus/) connect the daemon to the CLI and GNOME. Both
desktop programs read the [snapshot caches](cache/). Machine credentials
use the [HTTP client](client.py) and bypass local user data.
The browser and GNOME share [quota formatting](shared/presentation.ts).

The `dashboard-desktop` wheel packages both Python programs and the
[quota models and formatting](aiquota/) they share. Provider polling and
history stay on the server. The extension ships as a separate ZIP in the same release.
Spending policy and database access live in
[finance/plaid/spend](../finance/plaid/spend/).

## Desktop session

One `dashboard.service` user unit maintains an Authentik session and two independent
event streams. One GNOME extension, `dashboard@allegedly.works`, adds two panel buttons.
Each has its own menu and visibility switch. Existing panel preferences and both
on-disk caches survive the switch.

```sh
dashboard login          # sign in once for both quotas and spending
dashboard status         # check authentication, connection, source health and freshness
dashboard status --json  # include observation and retry timestamps
dashboard refresh        # reconnect and read both latest snapshots
dashboard logout         # clear credentials on this desktop and retain the caches
dashboard                # summarize both, even if one fails
dashboard --details      # expand both sections
dashboard --json         # include each section's view and state
dashboard aiquota --details
dashboard aiquota tmux
dashboard spend --pace-window 30d
dashboard aiquota --json
dashboard spend --json
```

When updating scripts, replace `aiquota` or `dashboard quota` with
`dashboard aiquota` and `plaid-spend` with `dashboard spend`. The overview and
status JSON keep the keys `quota` and `spend`.

The CLI and GNOME read `works.allegedly.Dashboard` on the session bus.
The `Session1` interface at
`/works/allegedly/Dashboard` owns `Login`, `Refresh`, `Logout`, `GetStatus`,
`WaitForLoad` and `GetSnapshot`. A snapshot contains the session status and both
views from the same turn of the daemon's event loop. The child objects `Quota`
and `Spend` expose `GetView`, `ViewChanged` and the same stream properties.
Spending also exposes `GetPaceHistory`.

The overview exits successfully when at least one section has data. Each
section command exits with status 1 when it has no view. Its `--json` option
keeps the original view on stdout and sends warnings to stderr. Use the
overview's `--json` option for structured status and a null view for any
missing section. Session actions are top-level commands only.

`Status` tracks the desktop connection. `SourceHealth` and `SourceDetail`
describe the service behind it. A connected stream can be waiting for its
first reading, degraded, or unable to load its source. The server sends
`health` events independently of `view` events, so a working heartbeat
cannot mask a failed database listener. `Freshness` distinguishes current,
stale, cached and unknown data. `ObservedAt` is the source timestamp in Unix
seconds, with zero for unknown. It comes from the oldest displayed provider
reading or linked bank sync. The session JSON also includes `generated_at`
when the server assembled the snapshot and `received_at` when the desktop
received it. Presentation ticks leave all three unchanged. On disconnect,
the daemon retains the last view and clears the previous source health.
After a collector restart, a failed refresh can reuse the same account's
last successful reading from the desktop cache. The error remains visible.
A successful discovery removes accounts that are no longer present.

`dashboard login` opens the browser and waits for the daemon to receive both
initial snapshots and the corresponding source health events. A source
outage ends the wait with an error even if cached data is available. The
server sends its latest quota reading immediately without
polling providers again. If a stream fails or is still loading 30 seconds after
authorization, the command exits with an error identifying that stream.
The daemon keeps running and the other section stays available. Refresh
reopens both subscriptions and uses the same wait. It does not force a new
bank sync or provider poll. Logout removes the desktop refresh token from
Secret Service and clears the in-memory token. The browser has its own
session and sign-out control.

The desktop uses the public `dashboard-desktop` client with PKCE. Secret Service
stores only the refresh token. A network failure on one stream leaves the other
running. The last successful data stays visible with an offline warning. If the
daemon is down, the CLI can still read each snapshot.

See [AI quota presentation](aiquota/README.md#presentation) and
[spending and offline behavior](cli/spending.md).

## Access boundaries

The [server](server/README.md) runs in `plaid-mcp`. A single process has access to
both sets of backend credentials. A bad startup configuration or a process crash
can take both views down. The two data sources keep their own storage, collectors,
health diagnostics and event streams.

Agentplane injects credentials by host, GET method and path. The server independently
checks the credential for the route. The existing `aiquota-read` grant includes quota
API reads and its existing ClickHouse history access. The separate, opt-in
`dashboard-spend-read` grant allows the spending view, events and pace history.
It grants no ledger, portfolio or direct database access. No preset includes it.

Outside a graphical session, supply the appropriate `DASHBOARD_BEARER_TOKEN` to
`dashboard aiquota` or `dashboard spend` for a direct API read. `DASHBOARD_API_URL`
overrides the base URL. Machine reads never fall back to a desktop cache or session.
Browser and desktop sign-in each provide access to both sections.

See the [Dashboard TODO](TODO.md) for planned stream changes.

## Breaking rollout

1. After merge, let CI publish the dashboard image under the existing `plaid-spend`
   image name. Let GitOps apply the Authentik providers, Secret copies, image pin
   and routes. Expect an interruption while they converge. The former hosts and
   clients cannot serve the new APIs. Verify the `dashboard` Deployment in
   `plaid-mcp`, the web login, both pages, `/readyz/quota` and `/readyz/spend`.
   Also check `aiquota_provider_scrape_success` on `/metrics` for each provider.
   A successful collection can contain failed account reads. Verify the
   `platforms-billing` mirror exists in `plaid-mcp` before startup.
   A `CreatedOnce` ExternalSecret can report ready while its existing Secret's
   Reflector annotations still name the old namespace. Restart the dashboard
   if the mirror arrives after startup. Its egress policy allows the nginx billing port only
   on Attendant pods.
2. Wait for the release pin sync on `devel` before rebuilding desktops. Check
   `nix/artifact-pins.json` for both `dashboard-desktop` and `dashboard-extension`
   together with the `aiquota` library. Update external
   bookmarks and Haku's private quota reference to the new host and `/api/quota/v1/quotas`.
3. From the updated checkout, run `sudo nixos-rebuild switch --flake .#wyrm2`
   or `sudo nixos-rebuild switch --flake .#rugged` on the corresponding machine.
   Atlas uses `home-manager switch --impure --flake .#atlas`. Log out of GNOME
   and back in to unload the two former extensions.
4. Run `dashboard login` once per desktop. Check `dashboard status` and both
   panel menus. Verify that going offline retains the figures and reconnecting
   clears the warning. The old native refresh token belongs to a different client.
5. After both OpenTofu workspaces have applied the retirement, remove the obsolete
   Secret deletion grants for `aiquota-oidc` and `plaid-spend-web-oidc-config`.

Rollback requires reverting the server, identity and route changes together,
restoring the previous release pins, then selecting the previous desktop
generation and restarting the session. There is no database migration.
