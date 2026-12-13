# Plaid Spend clients

This directory contains the per-user clients for `https://plaid-spend.allegedly.works`:

- `plaid-spend-daemon` owns the Authentik login, bearer token, SSE connection and session-bus API.
- `plaid-spend` prints the current card view and flexible allowance (when configured), reports the daemon status, or
  starts sign-in.
- The GNOME Shell extension renders the current allowance or statement-cycle spend and opens the login flow.

The CLI, extension and daemon are installed together by the `ducktape.plaidSpend` Home Manager module. The daemon starts
for the graphical session on opted-in hosts. The CLI works from a terminal in that user session without opening the
panel extension.

```sh
plaid-spend             # compact allowance, pace history and card summary
plaid-spend --details   # full allowance and card details
plaid-spend --pace-window 30d --history-days 14 --scale auto
plaid-spend --no-sparkline  # do not request pace history
plaid-spend --json      # print the API view as JSON
plaid-spend status      # show daemon connection and sign-in state
plaid-spend login       # start Authentik sign-in in the browser
```

From the repository, run the same CLI with:

```sh
bazelisk run //finance/plaid/spend/desktop:plaid_spend_cli
```

The CLI sparkline shows daily points for the selected rolling average; its history span is 7, 14, or 30 days and
its scale can start at zero or fit the data. Dots mark unknown coverage. In a terminal, points use the same green,
yellow and red leash thresholds as the panel; `--color never` disables color and `--color always` forces it.
The sparkline is unavailable if the daemon or server cannot provide history. `--json` retains the original view-only
JSON and does not fetch history. The CLI reads the same view and status over the session D-Bus interface as the panel extension. OAuth tokens remain
owned by the daemon and stored in Secret Service.

The panel's **Customize panel…** menu opens preferences for independently showing and ordering the status icon,
abbreviated available balance, pace window, pace percentage, and sparkline. Preferences choose the 7- or
30-day pace. The percentage compares the selected recorded purchase average with the daily leash, independently of
the existing forecast/pace warning also shown in the expanded view. Green means at or below the leash, yellow above 100% through 120%, and red above
120% or when the allowance is exhausted. The sparkline uses backend-calculated daily history, with a dotted line at
the current leash and gaps for unknown coverage. Each segment uses the same pace thresholds and colors as the panel text.
Its displayed time span, vertical baseline, leash line, and leash line color are
configurable separately from the rolling-average period. The menu rounds larger available balances.

## Wire contract

The daemon opens `GET /api/v2/events` on the configured HTTPS API base with
`Authorization: Bearer <access-token>`. The `text/event-stream` response supplies both the initial snapshot
and subsequent updates as full JSON `view` events. The daemon also accepts the default `message` event.
The daemon aims to reconnect 30 seconds before token expiry even while updates arrive. A 401 forces a
token refresh before reconnecting. Each view carries `generated_at`, `cards` and `spending`. A card has a
discriminated `statement_period` (`statement`, `provisional`, or `unavailable`) and server-computed spend,
pending, limit, percentage, alert, and sync fields.

When present, the `allowance` object supplies the available balance, monthly credit, daily reference rate, period-keyed
spend and recorded pace, unmatched charge totals, a separate forecast, next credit and sync time; unavailable allowance
states are shown without inventing a balance. Money fields use the currency's minor unit. The service supplies
`daily_reference_minor_units`; desktop clients use it without recalculating it. Card `spend_percent` and `alert_state`
are rendered as supplied; `spend_percent` is a decimal string in JSON. The panel derives the selected pace percentage
and its color from the supplied daily values; spend itself is calculated by the server. Null spend and unavailable
periods render as unavailable.

When the sparkline is enabled, the extension requests `GetPaceHistory()` from the daemon after each view update; the
daemon calls the authenticated `GET /api/v1/pace-history` endpoint on demand. Missing history or an older daemon or
server leaves the graph unavailable while the rest of the panel continues to work. This separate endpoint does not
change the strict view shape used by older clients. See the [API description](../README.md#api) for coverage and
reconstruction semantics.

`SpendView` uses the v2 tagged spending contract. Partial coverage keeps recorded spending visible alongside
the affected account labels. Upgrade the daemon, CLI, and GNOME extension together with the v2 server.

## Login and credentials

OIDC endpoints are discovered from the configured Authentik issuer. Login uses authorization code + PKCE (S256),
`state`, a fixed callback bound only to `127.0.0.1:43821`, and the public client ID `plaid-spend-desktop`. The client
requests `openid offline_access` so it can renew the API token after startup. Only the refresh token is persisted, as an
item in the user's Secret Service keyring; access tokens remain in daemon memory. The client never reads or writes Plaid
credentials.

Recent pace stays visible during an account coverage gap when the retained ledger has observations. The CLI puts
a `!` under incomplete windows, including in plain text. GNOME shades the corresponding sparkline ranges.

The daemon also persists a snapshot envelope at the user's platform cache directory (`plaid-spend/view-v2.json`). The
envelope contains the latest validated server view plus local `last_attempt_at`, `last_success_at`, and
`last_error` metadata. It loads the successful view before connecting, serves it while offline, and labels the client
offline with the snapshot's server `generated_at` time until a fresh event arrives. The cache contains view and refresh
metadata only; credentials remain in Secret Service.

The D-Bus interface is `works.allegedly.PlaidSpend2` at `/works/allegedly/PlaidSpend` on `works.allegedly.PlaidSpend`.
`GetView()` returns the latest server JSON view. `ViewChanged(JSON)` announces a new full view. Read-only `Status` and
`LastError` properties communicate local connection/login state. `LastAttemptAt` and `NextRetryAt` are epoch seconds as
D-Bus doubles; zero means there has been no attempt or no retry is scheduled. The daemon records an attempt before
opening the event connection, clears the retry time when an attempt starts or the daemon stops, and wakes a retry when
the network returns. Authentication-required and authorizing states have no automatic retry. The panel's desktop
attempt age is separate from the server's `last_synced_at` time. `Login()` starts the browser flow.

## Deployment assumptions

The backend must accept an Authentik access token issued for the configured OIDC client/audience and provide the
endpoints and event shape above. The default issuer slug and client ID are both `plaid-spend-desktop`; both can be
overridden in Nix if the Authentik provider is registered with different values. The OAuth provider needs the exact
callback URL `http://127.0.0.1:43821/callback` and permission to issue refresh tokens for `offline_access`.
