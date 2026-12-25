# Personal dashboard

[Overview](https://dashboard.allegedly.works/) puts AI subscription quotas and spending
on one page. Open [Quotas](https://dashboard.allegedly.works/quotas) for account details
or [Spending](https://dashboard.allegedly.works/spending) for the full finance dashboard.

## Desktop

One `dashboard.service` user unit maintains an Authentik session and two independent
event streams. One GNOME extension, `dashboard@allegedly.works`, adds two panel buttons.
Each has its own menu and visibility switch. Existing panel preferences and both
on-disk caches survive the switch.

```sh
dashboard login          # sign in once for both quotas and spending
dashboard status         # show each stream and its latest error
dashboard                # summarize both, even if one fails
dashboard quota --details
dashboard spend --pace-window 30d
dashboard quota --json
dashboard spend --json
```

`aiquota` and `plaid-spend` invoke those same subcommands. The CLI and GNOME read
`works.allegedly.Dashboard` on the session bus. The objects under
`/works/allegedly/Dashboard/` are `Quota` and `Spend`. Both expose `GetView`,
`ViewChanged` and `Login`. Spending also exposes `GetPaceHistory`.

`dashboard login` opens the browser and waits for the daemon to receive both
initial snapshots. The server sends its latest quota reading immediately without
polling providers again. If a stream fails or is still loading 30 seconds after
authorization, the command exits with an error identifying that stream.
The daemon keeps running and the other section stays available.

The desktop uses the public `dashboard-desktop` client with PKCE. Secret Service
stores only the refresh token. A network failure on one stream leaves the other
running. The last successful data stays visible with an offline warning. If the
daemon is down, the CLI can still read each snapshot. The Claude Code status line
reads the quota snapshot without making provider requests.

See [quota presentation](../aiquota/README.md#presentation) and
[spending and offline behavior](../finance/plaid/spend/desktop/README.md).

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
`dashboard quota` or `dashboard spend` for a direct API read. `DASHBOARD_API_URL`
overrides the base URL. Machine reads never fall back to a desktop cache or session.
Browser and desktop sign-in each provide access to both sections.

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
   and the updated `aiquota` library. A generation built before the pair lands
   omits the desktop package. Update external bookmarks and Haku's private
   quota reference to the new host and `/api/quota/v1/quotas`.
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
