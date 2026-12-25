# Plaid Spend

## Accounts with replacement Plaid IDs

A logical account can use more than one Plaid ID across its transaction
history. Configure the logical ID in the usual spending, card, and portfolio
selectors, and set its Plaid sources once at the root of the Spend policy.

```yaml
account_mappings:
  everyday_checking:
    label: Everyday checking
    current_plaid_account_id: example-current
    prior_transaction_sources:
      - plaid_account_id: example-original
        transactions_before: 2025-04-01
allowance:
  spending_account_ids: [everyday_checking]
```

Balance and freshness checks use the current ID. For transactions, each prior
source ends before its cutoff. The first prior source has no lower date bound,
each subsequent source starts on the preceding cutoff, and the current source
starts on the last cutoff. Dates refer to Plaid's posting date. Spend keeps
pending transactions only from the current source. Missing prior sources leave
holes in the affected reporting dates.

Choose each cutoff based on the retained data and the replacement ID's
backfill. Spend applies classification and reconciliation to the logical
account. The Plaid mirror keeps the original account and transaction IDs.

[Dashboard](../../../dashboard/README.md) serves spending at `/spending`. Its tabs use
hash URLs (`/spending#/spending`, `/spending#/transactions`, `/spending#/sustainability`,
`/spending#/net-worth`, and `/spending#/configuration`). The browser, desktop CLI, and
GNOME popup receive the same backend-computed view.

Card settings and the optional flexible allowance share one `spend-policy.yaml` in the
`plaid-spend-policy` Secret. Finance Flux generates it in the isolated `finance-spend-config`
namespace, and a Ducktape-owned ExternalSecret copies it into the app namespace. Finance
Flux has Secret-only permissions in its isolated namespace. The canonical policy is
`config/plaid-spend/spend-policy.yaml` in the private finance-agent repository.

## API

The response models in [`models.py`](models.py) and [`allowance.py`](allowance.py) define the wire contract. The
`//finance/plaid/spend:openapi_schema` build target exports the schema used for the browser types. Money
values calculated by the service are integer currency minor units. Original Plaid transaction amounts in the
authenticated detail view remain decimal strings in major units. Card percentages and sustainability rates are
`Decimal` values serialized as strings. Browser calculations use Decimal.js until the display/chart boundary.
The allowance response includes the required `daily_reference_minor_units` value, computed from the monthly credit and
rounded once to the nearest minor unit using half-up rounding. The spending signal compares observed pace to the
full-precision Decimal rate; clients display the supplied value without recalculating it.
Server-side policy models and YAML loading live in [`configuration.py`](configuration.py), separate from the response
models used by desktop clients. Loading preserves decimal tokens before validation, including tax rates and holding
corrections, using [`finance.yaml_decimal`](../../yaml_decimal.py).

- The shared spend configuration requires a root-level `time_zone` IANA zone.
  It determines local midnight for card, allowance, and sustainability reports,
  including when the allowance is disabled; `generated_at`, sync timestamps,
  and duration-based freshness stay UTC.
  Purchase days prefer Plaid's offset-bearing `authorized_datetime` converted
  to that zone, then `authorized_date`, then offset-bearing `datetime` (posting
  instant) converted to that zone, then `date`. Missing, malformed, naive, or
  exact-midnight timestamps fall back: Plaid documents default midnight times,
  which cannot reliably identify a purchase instant. Date-only values are used
  unchanged. This purchase day controls allowance activation, spend/pace windows,
  and transaction-list dates. Statement totals and classification `date_range`
  selectors still use the original Plaid `date`, exposed as `transaction.plaid_date` in the
  transaction row and its expandable details. A change to an existing policy
  shifts its next monthly credit instant; review that effect before rollout.
- `GET /api/spend/v2/view` returns card statements alongside a tagged `spending` state.
  `complete` carries recent spending plus an active or scheduled allowance. `partial` carries recent spending
  and issues by account display label. `unavailable` carries a reason when the ledger cannot be read or has no
  usable recent activity. `unconfigured` means the policy has no allowance.
  Recent periods report recorded positive flexible purchases, including retained purchases on detached accounts.
  During partial coverage, an omitted period has no usable observations. A zero in a reported period is a
  recorded value. Optional `estimate_period_id=rolling_7d|rolling_30d` selects the complete allowance forecast
  and spending signal. Omission uses the policy default.
- `GET /api/spend/v1/pace-history` returns 30 daily points for 7- and 30-day recorded flexible-purchase averages and the
  current daily leash. Each point marks whether its full window has account-history coverage. An incomplete window
  with recorded purchases shows their total divided by the full window length. An incomplete window with no recorded
  purchases has a null pace. It uses the same positive-purchase accounting as the allowance, including
  pending and provisional purchases and holding unconfirmed credits outside spend. The latest incomplete day is
  included. The series is reconstructed with current rules and reconciliations, not saved historical snapshots;
  earlier values can change. Coverage starts at first recorded activity unless stronger account evidence is configured.
  A detached account marks coverage incomplete from the inferred detach or last-sync day, whichever is earlier. An
  inactive or stale account uses its last-sync day. Missing accounts and gaps without a date mark all days incomplete.
  Dates use the policy time zone. The endpoint returns null if no allowance is configured.
- `GET /api/spend/v1/spending-history?history_days=90` exposes the same pace calculation for an explicit 7, 30, 90, or
  365-day graph, with per-day category totals and account-coverage flags. The parameter is required.
- `GET /api/spend/v2/transactions?period=rolling_30d` returns transaction explanations and a period summary. If a requested
  credit cycle is unavailable, the response identifies the actual `rolling_30d` period. Each row groups displayed
  transaction data under `transaction`, allowance classification and effects under `allowance`, and card statement
  effects under `statement`. Both effect objects are present even when their fields are unavailable or do not apply.
  The Transactions view applies the current allowance policy to retained history of configured spending accounts,
  including detached accounts on nonrevoked Items. It excludes transactions marked as removed. If an expected
  spending account is missing, detached, inactive, unsupported, or overdue for a sync, `spending.account_issues`
  lists the reasons and display labels. The summary then describes the retained rows in the report period.
  The current allowance balance and forecast require complete, fresh account coverage.
- `GET /api/spend/v1/net-worth` returns daily assets, debt and net worth using the mirror's existing balance snapshots
  for currently linked USD depository, investment, credit and loan accounts. Dated account history covers days
  before opening and supports zero before the first credit activity when history is complete from opening.
  A mapped account retains prior-source balance snapshots before its current Plaid ID's first usable
  balance capture. The transaction history cutoff still governs which source supplies postings.
  The series begins at the first complete day. Later days with missing observations or capture times more than
  one hour apart have null totals. Capture timestamps record when the mirror observed provider balances.
- `GET /api/spend/v1/configuration` returns the loaded policy for the read-only Configuration tab without Plaid account IDs.
- Allowance views mark relevant unresolved full reversal pairs as `Provisional:` in their existing note field;
  transaction rows identify both matched legs. The active allowance depends on carryforward since activation
  and recent pace.
- `GET /api/spend/v2/events` accepts the same optional estimate period and sends a complete `view` SSE event immediately and
  after `plaid_spend_changed` notifications. Idle streams send heartbeat comments.

Each spend route accepts the shared Dashboard browser session or a Bearer access token from
Authentik's `dashboard-desktop` OIDC client. Configuration is global to the service, so each
authorized identity sees the same view. The optional `PLAID_SPEND_VIEW_BEARER_TOKEN` grants
machine access to `/api/spend/v2/view`, `/api/spend/v2/events`, and `/api/spend/v1/pace-history`.

An unavailable statement period has no card total. A provisional period starts with the first recorded transaction and
is not a statement cycle. Minor units follow the currency's ISO precision (for example, USD cents and JPY whole yen).

The statement cycle starts the day after the latest credit-liability snapshot's `last_statement_issue_date`. A missing
date leaves cycle and spend values null and marks the card unavailable unless it can report a separately marked
provisional total since the first transaction; the service does not substitute calendar-month bounds. Posted and pending
amounts are summed separately, pending rows superseded by a posted transaction are dropped, removed rows and credit-card
payment transactions are excluded, and transactions with an explicit different currency are not included. Refunds retain
Plaid's negative sign. Spend percentage uses the configured limit; the alert becomes `warning` at its threshold and
`exceeded` at 100 percent. Card views identify both the Plaid account name and its institution when available.

## Shared transaction accounting

`allowance.prepare_accounting` prepares purchase dates, currency minor units, ordered rule matches,
pending supersession and confirmed full reversals once. `AccountingPolicy` supplies each view's choices
for the single `accounting_disposition` function. Allowance and consumption use the same `Disposition` enum. The statement API converts
shared results to its narrower `StatementReason` vocabulary at the response boundary.

| View               | Included kinds                                            | Negative credits            | Full reversals            | Reporting date |
| ------------------ | --------------------------------------------------------- | --------------------------- | ------------------------- | -------------- |
| Flexible allowance | Flexible and review                                       | Held outside spend          | Excluded                  | Purchase date  |
| Net consumption    | Fixed, flexible and review; configured category overrides | Confirmed refund rules only | Excluded                  | Purchase date  |
| Gross consumption  | Same as net consumption                                   | Held outside spend          | Excluded                  | Purchase date  |
| Card statement     | All; card repayments excluded                             | Signed credits              | Both signed legs retained | Posting date   |

For example, a confirmed purchase reversal contributes neither leg to consumption; a card statement
still reports each signed leg in its posting cycle. Projection windows and totals remain specific to
each view. Private reports call the same preparation and disposition functions as the app.

## Shared card configuration

The private policy file follows `SpendConfiguration` in [`configuration.py`](configuration.py). It requires `time_zone`
and a `cards` list even if you omit `allowance` to disable it. See the [synthetic policy](example-spend-policy.yaml)
for a complete example.

Use `null` for an optional limit or threshold. The service validates this file at startup and reads it from
`/etc/plaid-spend/spend-policy.yaml`. Until the policy Secret exists, the pod cannot start; a missing or invalid file
fails application startup. Reloader restarts the Deployment after updating it; the process does not watch for mounted
Secret updates. The spend database role can only read the Plaid source tables needed to compute spending and portfolio values; it does
not store or write this configuration.

Each card's `label` is its short display name. For spending accounts that are not cards, an optional top-level
`account_labels` mapping in the same private policy supplies short names keyed by Plaid account ID. A missing mapping
falls back to the Plaid account name. Card IDs cannot also appear in `account_labels`, so each display name has one
configured source.

Allowance rules are first-match-wins; one-offs are bounded rules in the same list, not Plaid-ID overrides (relinking
rewrites those IDs). See [one rule type, ordered](docs/allowance.md#one-rule-type-ordered-patterns-and-one-offs) for
the full rule contract. Review and negative-credit behavior is in the [allowance guide](docs/allowance.md). Conditions
can combine merchant or category matches, account type, merchant category code, counterparty type and name, and amount
sign. Private analyses use the same ordered matcher and policy file as the app. Required
`allowance.analysis_categories` entries map stable analysis-category codes to a display label and color; include
`unclassified` for purchases without a category. The Configuration API includes the catalog, and the Transactions
API includes each transaction's resolved category metadata. Display metadata does not affect rule matching or
allowance accounting.

See [full reversal pair configuration](docs/allowance.md#explicit-full-reversal-pairs) for matching constraints and unresolved-pair behavior.

## Runtime settings

All service settings use the `PLAID_SPEND_` prefix except `DATABASE_URL`:

- `DATABASE_URL`
- `PLAID_SPEND_CONFIG_PATH` (default `/etc/plaid-spend/spend-policy.yaml`)
- `PLAID_SPEND_API_OIDC_ISSUER`, `PLAID_SPEND_API_OIDC_CLIENT_ID`, `PLAID_SPEND_API_OIDC_DISCOVERED_ISSUER`,
  `PLAID_SPEND_API_OIDC_JWKS_URI`, and optional comma-separated `PLAID_SPEND_API_OIDC_SIGNING_ALGORITHMS` (default
  `RS256`)
- `PLAID_SPEND_WEB_OIDC_ISSUER`, `PLAID_SPEND_WEB_OIDC_PUBLIC_BASE_URL`, `PLAID_SPEND_WEB_OIDC_CLIENT_ID`,
  `PLAID_SPEND_WEB_OIDC_CLIENT_SECRET`, and `PLAID_SPEND_WEB_OIDC_SESSION_SECRET`; optional
  `PLAID_SPEND_WEB_OIDC_SESSION_SECONDS` (default 28800)
- optional `PLAID_SPEND_HOST` and `PLAID_SPEND_PORT`
- optional `PLAID_SPEND_VIEW_BEARER_TOKEN` for spending view automation
- optional paired `PLAID_SPEND_COINBASE__API_KEY` and `PLAID_SPEND_COINBASE__API_SECRET` settings. The
  deployed service receives these two properties from the existing view-only Coinbase credential Secret and signs
  Coinbase requests in memory.

The API resolver verifies Authentik RS256 access tokens against pinned issuer/JWKS metadata and requires the configured
audience and authorized party. The listener subscribes to committed `plaid_spend_changed` notifications from the
separate Plaid sync service.

## Optional flexible allowance

See [allowance setup and accounting](docs/allowance.md). The allowance is read-only and uses the private Flux-managed
policy; no payment rail is controlled.

## Experimental sustainability

`GET /api/spend/v1/sustainability?window_days=90` and `/spending#/sustainability` show total mandatory, flexible and provisional
consumption annualized over complete days in the configured `time_zone`. Optional private `sustainability` configuration
selects the lookback windows, scenario reference rates, eligible asset/liability accounts, exact
`sources.plaid.holding_value_corrections` and `excluded_securities` selectors, Coinbase inclusion, documented effective
withdrawal-tax assumptions, and known coverage issues. Without this section
the page reports that the feature is unconfigured. Its classification rules and spending accounts come from the
existing allowance; history includes purchases before the allowance's activation date. Identified transfers, card
repayments and other excluded flows do not count as consumption. Explicit `include_excluded_categories` overrides
allow a separately reviewed exclusion to count here. Only negative transactions matching an explicitly listed
`confirmed_refund_rule_ids` rule offset consumption; other credits stay held outside spending.

Annualized spending is `net consumption × 365.2425 / covered days` and excludes withdrawal taxes. The optional
effective tax fraction is a share of gross withdrawals, so estimated annual funding is
`annualized spending / (1 - rate)`. A supplied rate requires a dated explanatory assumption. The displayed draw rate
is tax-inclusive funding divided by current eligible portfolio value, assuming no other income. Without a documented
tax assumption, funding and withdrawal percentages remain unavailable; consumption amounts are still available.
Rates are finite decimal fractions and are serialized as JSON strings; currency amounts remain integer minor units.
The reference markers are scenarios, not guarantees of lifetime sustainability.

If a portfolio valuation is unavailable, complete spending history remains visible in dollars. The chart can include
modeled withdrawal taxes when a tax assumption exists; withdrawal percentages and reference comparisons remain hidden
until a usable portfolio is available. Missing spending history is still shown as a gap.

Reversal reconciliation is shared with private reports through typed reason codes, matched record references,
purchase days and posting selector bounds. Resolve all retained history before selecting a report period.
An unresolved assertion excludes neither leg: ordinary classification and refund handling continue. Affected
numeric estimates have status `provisional`; irrelevant fully matched assertions do not change a period's status.
Missing legs have unknown purchase-day scope, so posting bounds alone cannot establish that a period is unaffected.
Source/unit failures still block valid calculation. `ready` means no relevant unresolved reversal assertion in
addition to the existing readiness checks; it is not an assurance that all financial assumptions are verified.
Historical points carry their own status, and historical-only issues are labeled separately from the current estimate.
Calculators return typed reconciliation evidence alongside their numeric view. API and terminal presentation adapters
render the explanatory messages; the allowance adapter uses its existing note field for strict terminal clients.

`GET /api/spend/v1/sustainability/windows` returns all configured windows from one transaction snapshot,
portfolio valuation and observation time. The page overlays their annualized trailing simple moving averages;
individual visibility checkboxes control curves independently of the spending-detail window selector below the graph.
That selector changes the headline gauge, scenario comparisons, spending breakdown and account-history coverage.
Portfolio valuation, tax assumptions and graph visibility remain shared. Detail selection is retained in the hash URL
and switches without fetching another snapshot.

The chart defaults to annual funding including withdrawal taxes. A local switch changes dollar labels to annual
spending excluding taxes. Withdrawal percentages remain tax-inclusive in both modes. Dollar and percentage axes
share the same canonical rate bounds and tick positions, fitted to visible curves and reference scenarios with
padding instead of anchoring at zero; the dollar conversion includes the tax fraction when showing consumption.
The switch cannot create a different apparent volatility or change the implied withdrawal percentage.
Tooltips compare a common endpoint with each curve's own inclusive dates including years, spending,
estimated withdrawal taxes, gross funding and required percentage. Curves retain independent startup dates and
coverage gaps; missing longer-window history does not truncate shorter-window curves.
Without a tax model, explicitly selecting spending shows dollars alone, with no reference-rate lines or percentage
axis. This linear conversion relies on the current fixed effective tax fraction and current portfolio denominator.

The headline annualizes the latest contiguous covered suffix ending yesterday when it is shorter than the selected
lookback, with a partial window label. It never averages disjoint known days across unknown history. Historical chart
points require the entire selected window: a 30-day point includes its endpoint and
the preceding 29 complete days. Startup windows are omitted to avoid annualizing one or two days of monthly bills.
Later windows crossing missing coverage are null, leaving visible gaps; earlier complete windows remain available
even when the current headline has no covered suffix.

By default, an account's first recorded transaction establishes an inferred history boundary, not its opening date.
Optional private top-level `account_history` entries separate account-opening evidence from documented complete
history. Keys must identify selected spending accounts. Both evidence types require a nonblank source and an `as_of`
date; neither Link creation nor requested Plaid history depth proves completeness. For example (synthetic only):

```yaml
account_history:
  example-new-card:
    opening:
      earliest: 2025-05-10
      latest: 2025-05-14
      source: User-reported approximate account opening, based on bank documents.
      as_of: 2025-07-01
    coverage:
      complete_from: 2025-05-10
      source: Independently verified complete history from account opening.
      as_of: 2025-07-01
```

Dates strictly before the earliest possible opening are known zero. Opening evidence alone leaves any interval from
that bound to the first recorded transaction unknown. A documented `complete_from` replaces the inferred boundary;
it is an explicit assertion of completeness, not a date derived automatically from successful sync. An unused account
can therefore have known coverage without transactions. A transaction predating the earliest opening bound is retained
and raises an evidence conflict that blocks funding estimates, including when observed on the current incomplete day.
The page identifies limiting accounts and expands their boundaries and evidence without exposing account IDs.
Plaid's Item-wide `HISTORICAL_UPDATE_COMPLETE` status confirms backfill completion, while `has_more=false` confirms
pagination drained; neither supplies an account's earliest available date.

Portfolio value is selected gross USD assets minus signed liabilities minus the current value of explicitly excluded
security positions. Holdings are not added to their account balances. Each Plaid holding-value correction selects an
exact account and one or more security IDs with a positive finite `value_multiplier`. Multipliers require `Decimal`
in Python and decimal notation in YAML (for example, `2.0`). Corrected holdings in that account must reconcile to its
balance. Exclusions contain selectors only; a matching correction is applied before an
excluded holding is subtracted, and corrections can also apply to included holdings. Enabled sources must be complete
and fresh for a percentage to appear. The Coinbase source covers returned brokerage
wallets and current USD spot quotes, including held quantities, not external wallets or every Coinbase product.
The backend signs view-only GET requests in memory, caches ready valuations for 60 seconds, and retries unavailable
reads on the next request.

Read-only analysis clients can reuse `plaid_valuation.value_plaid_rows` without importing the database or Coinbase
clients. Portfolio reads execute SQLAlchemy Select builders against active accounts, the latest complete capture for
each Item, and its explicit per-account coverage. Convert header timestamps to timezone-aware `datetime` objects,
validate them as `AccountObservation` / `HoldingObservation`, and pass holdings for the configured correction/exclusion
accounts. Successful calls return `PlaidValuation` with named gross assets, signed liabilities and exclusions in USD
cents. Unavailable data raises `PlaidValuationError`; it never returns a zero-valued portfolio.
`corrected_holding_value` applies the same exact-position policy corrections to allocation detail rows.

For each account with corrections or exclusions, Spend takes the current balance, currency and observation time from
that same holdings capture's account-coverage row. Other selected accounts continue to use their latest balance
snapshots. [Holdings captures](../db/README.md#holdings-captures) define which capture is current and when a read
fails closed. A covered capture with no holding rows means zero current positions, so an excluded or corrected
security absent from that complete capture has value zero. An uncovered or never-captured account, or an unapplied
holdings event, leaves a required holding read unavailable. This keeps ordinary accounts usable with transaction-only
freshness while requiring a coherent holding observation wherever policy adjustments depend on positions.

Every historical spending point uses **today's** eligible portfolio; historical asset values are not reconstructed.
Partial windows annualize only their contiguous covered days and are labeled. Inferred transaction boundaries are
not proof of complete linked spending. Asset
observations, transaction posting and transfer settlement can arrive at different times. Private `known_issues` notes
appear on the page alongside source errors. Historical asset-denominator charts and richer tax models remain
follow-ups. No financial-account writes are performed.

The Transactions page summarizes policy-excluded flows by analysis category and currency for the selected period.
Gross debits and credits remain separate, including pending rows with a pending count; these are ledger flows, not
additional consumption. Selecting a group filters the existing transaction list. Full reversals, replaced pending
rows, foreign-currency dispositions and held refunds remain distinct accounting reasons and are not included in
this policy-exclusion summary. Categories describe economic purpose independently of report inclusion.
