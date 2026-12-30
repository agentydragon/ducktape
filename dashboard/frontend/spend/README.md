# Plaid Spend web UI

The React/Mantine spending pages are part of `//dashboard/frontend:bundle`. The dashboard
server serves the app under `/spending` and the authenticated bundle under `/static`.
Tabs use `/spending`, `/spending/transactions`, `/spending/configuration`,
`/spending/sustainability`, and `/spending/net-worth`. Browser history and
same-origin sign-in restoration preserve the selected path and its query string.

The pages use `/api/spend/v2/view` and `/api/spend/v2/events`. The charts and detail tabs
use `/api/spend/v1/spending-history`, `/api/spend/v2/transactions`, `/api/spend/v1/configuration`,
`/api/spend/v1/sustainability/windows`, and `/api/spend/v1/net-worth`.
Configuration omits Plaid account IDs. The view and transaction responses carry typed period reports and a separate
forecast; the web types are generated from the Pydantic OpenAPI schema. The Spending page's estimate-window control
requests a 7-day or 30-day server forecast through both the view and live-event routes. The daily category-stacked
Chart.js chart has an independent 7/30/90/365-day history selector and optional 7-day and 30-day moving averages from
the shared pace-history calculation, plus the server-provided monthly-credit-equivalent daily leash. Its category
legend highlights bars on hover, focus or selection. Transaction category keys resolve to configured labels and colors
shared with the chart. Card statements and the Transactions tab keep their own periods. Transaction rows use short
account display names and show counterparties. Expanded details show the allowlisted Plaid fields as JSON. The details
can contain account and transaction IDs, so they are available only through the authenticated route. The purchase
estimate is advisory only. Verify layout in an authenticated browser after deployment before calling visual regressions
resolved.

Explanatory copy uses progressive disclosure: short definitions sit beside their labels in the shared
`//util/frontend:help_tooltip` component, while longer chart and calculation explanations live in expandable sections.
Values, units, selected periods, tax treatment, experimental status and current data problems remain visible. Help is
available by hover, keyboard focus or tap, with Escape and outside-pointer dismissal. Keep general methodology out of
repeated per-metric captions; keep transaction-specific classification reasons in the existing expanded row details.

## Visual tests

Suites in [`visual/`](visual/) each mount one page or panel with JSON that Bazel builds from the API's Python models
([`testing/export_visual_data.py`](testing/export_visual_data.py)). To add a scenario, add it there, then capture it in
`<suite>.test.ts`. The suite in [`../visual/`](../visual/) mounts the whole dashboard and tests its routing, event
streams and sign-in.
