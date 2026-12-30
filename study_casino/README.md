# study_casino

[Study Casino](https://casino.allegedly.works) pays study credits. Wager or
convert credits for prize tokens. Winnings cannot be wagered again.
Install the React PWA from Edge/Chrome on Windows or Safari on iPhone.
[Future work](TODO.md) · [Wire and changelog conventions](AGENTS.md)

## Auth

[Authentik](../tf/gitops/sso-providers/provider_study_casino.tf) uses
[Authorization Code + PKCE](../util/oidc_login.py) via `/auth/login` and
`/auth/callback`. The signed cookie expires after 30 days or at ID token
expiry, whichever comes first. Logout requires a same-origin POST to `/auth/logout`.

- [Settings](config.py) require `STUDY_CASINO_{OIDC_ISSUER,OIDC_CLIENT_ID,OIDC_CLIENT_SECRET,SESSION_SECRET}`
  together and `STUDY_CASINO_RNG_SECRET` with OIDC. Partial or blank login
  settings fail startup. Omitting all four enables unauthenticated local user `default`.
- [HTTP and WebSocket admission](auth.py) uses usernames for row ownership.
  Comma-separated `STUDY_CASINO_ADMIN_USERS` manage all prize catalogs via
  actions. `/admin/*` is read-only. Other users can only redeem prizes.

## State and replay

[Schema](models.py) in CNPG `study-casino-db`, scoped by `user_id`.
[Alembic migrations](migrations) run at startup.

- [Study awards](credit_award.py) and [tunables](credit_constants.py).
  Balances and `*_millis` use integer millicredits (×1000). Wagers and daily
  bonus settings use whole credits. [Import](actions.py) accepts decimal
  credits. Tokens are integers. Pacific-day streaks and first bonuses never
  rewind on session edits or deletions.
- [Store](store.py) serializes mutations on the user’s balance. Retrying
  `client_action_id` for that user returns the saved ledger result.
  Import/reset first snapshot state. DB constraint failures roll back.
  `ActionRejectedError` returns 409 with structured rule detail.
- Preserve `client_reported` game events (before 2026-05-07) and
  `legacy_client_sync` ledger rows. Keep historical literals readable.
- Token amounts in `prize_log`, `game_events` and `ledger_events` are never
  rescaled. Multiply by 1.2 (recorded before [changelog](changelog.py) entry 1)
  or 0.6 (between entries 1 and 2) to compare them with current prices.
- [Game rules](game_rules.json) include wheel and symbol order.
  [Replay](rng.py) requires that order, stored seeds and RNG call audits,
  and the matching versioned RNG secret outside the database.

## Wire surface

[FastAPI](app.py) serves the [Vite bundle](frontend/BUILD.bazel) and API.
[`main.jsx`](frontend/main.jsx) unregisters old service workers.
[Client](frontend/sync.js) and [state hook](frontend/use_casino.js) refresh
`GET /state` after actions and on `/ws` `state_changed` messages.
[Fan-out](web_support.py) reaches the user’s tabs on the same process.

- Active timers live in `localStorage`. Completion, backfill and import
  persist sessions. `POST /actions/*` also handles conversions, prizes,
  changelog acknowledgments and resets.
- `POST /casino/{slots,roulette,blackjack}/*` settles games on the server.
  Blackjack hands persist between actions. Reads include `/casino/stats`,
  `/admin/casino/stats?user=`, `/me` and `/healthz`.

## Compatibility

- **Runs:** one instance, namespace `study-casino` in the ducktape cluster.
- **Cut:** backend `fast`; anything an open tab or installed PWA still uses, `on rollout + 4 days`.
- **Outside:** JSON files users exported, which `POST /actions/import` reads back. No cut is set for these; ask.
- **Keep:** the historical ledger and game rows under [State and replay](#state-and-replay), and what replays them.

## Build

```bash
bbr test //study_casino/...
bbr build //study_casino:image
bbr build //study_casino/frontend:bundle && bb run //study_casino:server   # local dev
```
