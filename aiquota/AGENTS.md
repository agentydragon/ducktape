@README.md

# aiquota — agent notes

Follow the shared [personal dashboard presentation expectations](../docs/personal_dashboard_presentation.md).

Three surfaces render one data model (<models.py>):

- **CLI** `aiquota` (<../dashboard/cli/quota.py>, <../dashboard/cli/quota_text.py>)
- **GNOME extension** (<../dashboard/gnome/quota/quota.js>)
- **Browser dashboard** (<../dashboard/frontend/quota/>, served by the API)

## Surfaces in lockstep

Any presentation change to one surface is mirrored in the other two (the user reads them side
by side and reports drift as a bug): current paid/extra state when it adds information,
window rows (label, used %, reset, forecast; numeric pace in details), labelled balance and
grant rows, and explicit stale/error/reset-pending states. Keep window rows present in paid mode.
The tmux segment and the GNOME panel are intentionally compact summaries (README § Presentation).
Shared quota presentation decisions live in <render/view_model.py>. Its display selection identifies
the current or last substantive result and its timestamp; clients render that selection and
the latest fetch error without choosing a fallback themselves. Prepaid balance can have a
separate stale timestamp because it is fetched independently. `balances` and `grants` normalize
provider-specific billing fields while retaining organizations, units, grant restrictions, and
separate pools. Dates use `format_deadline` / `formatDeadline`; never add local date formats.
`stale_at` is the server-owned freshness deadline; disconnected clients can compare their
clock to it without inventing an age threshold. A passed reset deadline means awaiting a
new reading, never a refilled bucket.

GNOME and web consume <../dashboard/shared/presentation.ts> for dates, money, reset timing and freshness
deadlines; keep these helpers free of React and GNOME imports.

The API emits time-refreshed window presentation views on the event stream. Python computes
pace, forecast, tint and meter position once in the shared view model; the CLI, browser and
GNOME extension render those fields. Presentation updates do not poll providers. The desktop
daemon forwards the server view and only writes its raw cache when the quota data changes.

Scenarios in `testing/fixtures/*.yaml` are `AllQuotas` Pydantic model data with fixed timestamps.
CLI snapshots (`../dashboard/cli/test_quota_text.py`) load those models directly; GNOME and browser fixtures
are generated through `to_view(...).model_dump(mode="json")`, the same snake_case view contract
served by `/api/quota/v1/quotas` and the desktop daemon. GNOME passes that payload through `_loadViewData`.
The scenarios feed GNOME renders (`../dashboard/gnome/quota/test_render.py`) and dashboard screenshots in both
themes (`//dashboard/frontend/quota:screenshots`).

GNOME layout bugs: reproduce in `//dashboard/gnome/quota:test_render` with `GNOME_LAYOUT_DEBUG=1` and read
the actor tree and overlay it publishes (<../gnome/README.md#layout-debugging>); assert the
layout relation in a test rather than eyeballing a screenshot.

**The board must survive embedding**: `../dashboard/frontend/quota/board.css` is `aiquota-`-prefixed with the
palette scoped to `.aiquota-scope` and derived from the host Mantine theme; the host supplies
`MantineProvider` and Mantine styles. The component neither fetches nor reads a clock (host passes
`now`). No bare element selectors, `:root` tokens or `useEffect` fetches.

## Provider API quirks

- Claude OAuth usage and z.ai monitor APIs return camelCase: models need
  `alias_generator=to_camel`, else fields silently parse as `None` (CLI shows "no credentials
  found" / "0m to renew"). New providers: same config, plus a test round-tripping a realistic
  response.
- "Currently over plan" = an exhausted window with extra usage enabled; it does not prove
  requests are happening or a charge was incurred. `ExtraSpend.is_enabled` only means the
  feature is on; `used_usd` is month-cumulative. Surfaces consume this via `currently_over_plan`,
  `extra_status` and `monthly_extra_spend` in <render/view_model.py>; the display rules are in
  README § Presentation. Disconnected GNOME and web clients recheck the deadlines behind the
  current paid/extra signals via `quotaActivity`.
