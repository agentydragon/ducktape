# study_casino

Single-user habit-tracking "casino": study to earn credits, gamble credits for tokens, spend
tokens on self-chosen prizes. Credits → tokens is one-way (casino or explicit conversion), so
winnings are never re-gambled. React PWA installable on Windows (Edge/Chrome) and iPhone
(Safari → Add to Home Screen). Lives at <https://casino.allegedly.works>.

## Layout

- `app.py`: FastAPI REST + thin WebSocket fan-out, serves the frontend
- `store.py`: `SqlStore`, idempotent server-action runner over Postgres
- <game_rules.json>: roulette wheel, bet multipliers and slot paytable shared by the server and UI.
  Wheel and symbol order affect RNG replay. `games.py` settles wagers with the audited RNG in `rng.py`.
- `credit_award.py`, `credit_constants.py`: millicredit accounting, streak/daily bonus (credit
  system v2) and its tunables
- `state.py` / `actions.py` / `events.py`: wire models (reads, action results, game outcomes)
- `export_schema.py`: schema-only app printing OpenAPI to `:frontend_openapi_json`; the frontend
  generates and compiles `//study_casino/frontend/lib:schema_zod`
  (`schema_zod.js` and `.d.ts`)
- `migrations/`: Alembic, applied at startup against CNPG
- `frontend/`: `sync.js` (REST + WebSocket client, Zod-parsed), `use_casino.js` (state +
  mutations hook), one `.jsx` per view/game; bundled via `//devinfra/js:vite_bundle.bzl`.
  The bundle does not ship a service worker; `main.jsx` unregisters workers left by older
  deployments.

## Auth

OIDC Authorization Code + PKCE uses `util/oidc_login.py`: `/auth/login` → Authentik →
`/auth/callback` → signed identity/expiry cookie. `auth.py` retains Casino-owned HTTP/WebSocket
guards and username-based row ownership. Sessions expire at the earlier of 30 days or the ID
token expiry; `/auth/logout` accepts a same-origin POST. Existing cookie formats require a fresh login. Configure `STUDY_CASINO_OIDC_ISSUER`,
`STUDY_CASINO_OIDC_CLIENT_ID`, `STUDY_CASINO_OIDC_CLIENT_SECRET`, and
`STUDY_CASINO_SESSION_SECRET` together; empty or whitespace-only values are invalid, and a
partial configuration fails settings validation before the app serves requests. With all four
unset, the app accepts requests as user `default` for local development and tests. Authentik
resources: `tf/gitops/sso-providers/provider_study_casino.tf`. Users in
`STUDY_CASINO_ADMIN_USERS` (comma-separated) manage everyone's prize catalogs; `/admin/*` is
read-only. Non-admins may redeem prizes but cannot create, update, or delete them, even their own.

## State

Postgres (CNPG `study-casino-db`), one shared schema with rows scoped by `user_id`. Credits are
integer **millicredits** (×1000) in every column and wire field (`*_millis`); tokens and wagers
are whole integers.

- `balance`: credits, tokens per user (CHECK `≥ 0`)
- `credit_state`: streak + daily bonus (Pacific days, append-only)
- `sessions`: completed study sessions; in-progress ones exist only client-side
- `prizes`, `prize_log` (append-only redemptions)
- `changelog_acks`: per-user cursor into the in-app changelog (`changelog.py`)
- `ledger_events`: append-only audit of every server action, keyed by `client_action_id`
- `game_events`: casino settlements
- `rng_action_audits`, `rng_call_audits`: seed context and per-call parameters/results for replay
- `state_snapshots`: dumps taken before `/actions/import` and `/actions/reset`
- `blackjack_hands`: in-flight hands between deal and settlement

## Wire surface

`GET /state` (balance, sessions, prizes, prize log) is cached by the frontend and refetched
after each successful action and on each `/ws` `{"type":"state_changed"}` broadcast (sent to all
of the user's tabs). Mutations are `POST /actions/*` (sessions, convert, prizes, changelog ack,
import/reset) and `POST /casino/{slots,roulette,blackjack}/*`; reads include `/casino/stats`,
`/admin/casino/stats?user=`, `/me`, `/healthz`.

- Active timers live in client `localStorage`; completion and backfill actions create session rows,
  and `/actions/import` can also restore them.
- Every action carries a `client_action_id`; a retry returns the original result (stored on its
  `ledger_events` row) without replaying the mutation.
- Historical rows keep their literals: `game_events` before 2026-05-07 have
  `source="client_reported"` (`server_resolved` after), pre-cutover `ledger_events` have
  `source="legacy_client_sync"`; both stay in `models.py` (`GameEventSource`, `LedgerEventSource`)
  so old rows deserialize. Do not write a migration that rewrites them.
- Casino RNG is a deterministic HMAC-SHA256 stream; the DB stores seed material and each call's
  parameters/result, while the versioned `STUDY_CASINO_RNG_SECRET` stays outside it and is
  needed to replay.

## Validation

DB CHECKs and Pydantic validators enforce rules (`balance.credits/tokens ≥ 0`,
`prizes.cost > 0`, non-empty `sessions.subject`, …). A CHECK violation raises `IntegrityError` at
commit and the `run_server_action` transaction rolls back. `ActionRejectedError("rule", "msg")`
yields a 409 with structured detail (e.g. `rule="insufficient_credits"`).

## Build

```bash
bbr test //study_casino/...
bbr build //study_casino:image
bbr build //study_casino/frontend:bundle && bb run //study_casino:server   # local dev
```
