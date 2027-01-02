# FIRE dashboard plan

Build a household page that pairs recent account spending with the distribution
of financial-independence outcomes under named economy models. It is an app
composed from Augur building blocks ([../augur/README.md](../augur/README.md) § Using Augur), not a
new Augur product surface.

## Report requirements

- Show recent spending over a chosen number of months and how far it is above
  or below the sustainable amount.
- Show the probability of staying on the current spending tier at 10, 20 and
  30 years, stepping down to a fallback tier, and exhausting that fallback.
- Explain a one-off purchase in runway days and change to sustainable annual
  spend. Keep a probability delta secondary and compare the paired estimate
  with its uncertainty before interpreting it.
- Name the model behind each figure and show its standard error. State the
  important exclusions and the direction they may bias the result.

The sustainable-spend curve reports the spend at which the probability of
remaining on a tier at year 30 reaches selected targets such as 80%, 90% or
95%. Compute it by bisection on common random numbers. Compute purchase effects
as paired differences on those same paths. Precomputed bundles should answer
common marginal questions in under a second, carry an as-of date and be refused
when stale. Results should support a diff by model, spending basis and book.

## Ownership

| Data or behavior                                         | Owner                           |
| -------------------------------------------------------- | ------------------------------- |
| Balances, holdings and transactions                      | [Plaid sync](../plaid/)         |
| Transaction classification                               | [Budget classifier](../budget/) |
| Cash-flow forecast, including dated changes              | Dashboard                       |
| Rollout loop, spending rules and report figures          | Dashboard                       |
| Settlement, taxes, holdings and economy models           | [Augur](../augur/)              |
| Household identities, data, configuration and deployment | Private downstream repository   |

Keep household numbers and identities out of this repository. Static category
budgets, next-month bill forecasts inside Augur and presentation inside Augur
are outside this plan. The dashboard's cash-flow forecast enters a world through
`World.declare_flow`.

## Delivery order

1. Notebook: run the loop and plot outcome fans, per-path tiers and a drilled-
   down path.
2. Daily report: refresh accounts and classifications, load a current bundle
   and publish a static page.
3. Interactive page: add a purchase input answered from precomputed bundles.

## Decisions before implementation

- Host the page in an existing internal UI or as a separate app.
- Choose the headline sustainability probability and horizon; the curve can
  expose other targets.
- Set bundle rebuild triggers and the wealth/spending thresholds. Model changes
  and bundle age are also candidates. A full grid takes hours of CPU time, so
  it should not rebuild daily by default.
- Decide whether spending variance uses a distribution for fat-tailed
  categories or fixed scenario levels.

Augur's remaining midyear-start requirement is tracked in its [calendar work](../augur/PLAN.md#calendar);
the dashboard must supply year-to-date income, gains, loss carryover and tax
payments when starting outside January.
