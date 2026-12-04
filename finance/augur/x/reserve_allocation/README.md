# Stock, bond, and Treasury-bill allocation replay

The experiment replays every complete historical window of the configured
length using the same stock, bond, bill and inflation years for every
allocation. It uses the [Guyton-Klinger annual panel and world composition](../../study/guyton_klinger/README.md).
An untaxed total-return proxy represents each sleeve. A separate, explicit
percentage of gross withdrawals models taxes. The model does not compute
taxes by instrument, tax lot or realization. Transaction costs and fees are
outside the model.

Run the checked-in synthetic example from the repository root. Choose a new
directory for output.

```bash
bb run //finance/augur/x/reserve_allocation:run_bin -- \
  --config "$PWD/finance/augur/x/reserve_allocation/example.json" \
  --panel "$PWD/finance/augur/x/reserve_allocation/example_panel.csv" \
  --output-dir "$example_output"
```

The JSON config supplies the horizon in years, annual target and protected
spending in whole starting USD, the opening gross draw, annual spending
guardrail, and withdrawal tax as integer basis points, and one or more
allocations whose three weights sum to 10,000. It also supplies a source
description for the annual panel. The opening portfolio is the target spending
grossed up for taxes and divided by the opening gross draw rate. The opening
portfolio is already at each scenario's target weights.

Each January the experiment indexes the two budgets to CPI. It caps intended
spending at the guardrail percentage of marked wealth after allowing for taxes,
bounded by the protected budget and the target. It sells overweight assets to
fund spending and restores the allocation weights against the post-withdrawal
portfolio each January, including during drawdowns. When the portfolio cannot
fund the intended withdrawal, it pays what it can and records the protected
shortfall. An exhausted portfolio continues with zero payments.

Use a CSV with the header specified by
[`panel.py`](../../study/guyton_klinger/panel.py). For an already aggregated
total-return series, place the return in the corresponding price column and
set the income column to zero. Bills use the cash income column. Use fractional
returns and CPI changes and supply complete, consecutive years.

`trajectories.json` records the model ID, config, panel checksum and one annual
sequence per allocation and start year. Ending assets, actual spending paid,
cuts from target that the policy requested, and unpaid protected spending are
in start-of-window USD cents. The values across overlapping windows are
descriptive historical results. Years within one window and overlapping
windows share observations.

For private inputs, prepare the launcher on the local machine with
`bazelisk run --script_path="$launcher" //finance/augur/x/reserve_allocation:run_bin`
after configuring the usual Bazel environment. Then invoke the launcher
directly with the runtime arguments. Keep private inputs and outputs outside
the Bazel workspace so the build only sees public sources and test fixtures.
