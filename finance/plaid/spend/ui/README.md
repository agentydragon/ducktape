# Plaid Spend web UI

React/Mantine client for the authenticated Plaid Spend web view. `//finance/plaid/spend/ui:bundle` uses the shared
`vite_bundle` macro; the Python service serves its `dist` under `/static` behind the session middleware. The tabs use
hash URLs: `/#/spending`, `/#/transactions`, `/#/sustainability`, `/#/net-worth`, and `/#/configuration`. The browser handles tab history; the server serves
only `/`. A signed-in browser can open these URLs directly; the existing sign-in flow returns to `/` after
authentication. Spending data comes from `/api/v2/view` and `/api/v2/events`. The Spending chart uses
`/api/v1/spending-history?history_days=...`, the read-only Transactions tab uses `/api/v2/transactions?period=...`, and the Configuration tab uses
`/api/v1/configuration`. Net Worth uses `/api/v1/net-worth` for linked balance history. The API routes accept either the browser's signed cookie or a desktop Bearer token.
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
