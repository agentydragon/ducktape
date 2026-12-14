# Budget classifier

[Augur’s Budget tab](../augur/frontend/budget/workspace.tsx) and the
[Beancount exporter](../beancount_export/runner.py) classify Plaid transactions with the
[same PostgreSQL read model](sql_read_model.py). It excludes pending and removed transactions
and revoked links. [BudgetService](service.py) supplies date windows, bucket drilldowns and
[CSV exports](csv_export.py) for the [HTTP routes](../augur/api/server.py).

## Configure the classifier

Add a top-level `budget` block to the deployment’s private [Augur config](../augur/api/config.py).
The exporter reads just this block. Keep merchant names, Plaid IDs and overrides private.
The [schema](schema.py) defines the supported conditions, account mappings and validation rules.

```yaml
budget:
  source:
    database_url_env: AUGUR_PLAID_DATABASE_URL
    plaid_account_ids: [] # All accounts visible to the connection. Restrict this on shared mirrors.
  buckets:
    - { id: groceries, label: Groceries, kind: expense, direction: outflow }
    - { id: medical, label: Care, kind: expense, direction: outflow, family: health }
    - { id: reimbursement, label: Reimbursements, kind: inflow, direction: inflow, family: health }
    - { id: other, label: Other spending, kind: expense, direction: outflow }
    - { id: other_in, label: Other receipts, kind: inflow, direction: inflow }
  default_outflow_bucket_id: other
  default_inflow_bucket_id: other_in
  rules:
    - kind: match
      bucket_id: medical
      condition:
        kind: all_of
        conditions:
          - { kind: name_substring, pattern: Example Clinic }
          - { kind: amount, min: 50 }
    - { kind: merchant_substring, pattern: Example Health Plan, bucket_id: reimbursement }
    - { kind: pfc, primary: FOOD_AND_DRINK, detailed: FOOD_AND_DRINK_GROCERIES, bucket_id: groceries }
  lumpy_threshold_usd: 500
```

Classification tries transaction-ID `overrides`, then the first matching `match_overrides`
entry. Both can cross directions. Otherwise the first matching rule with the right direction
wins, with separate defaults for outflows (nonnegative Plaid amounts) and inflows (negative).
Put specific matches before broad personal finance category (`pfc`) fallbacks. A transfer in
both directions needs two buckets. A shared `family` groups charges and reimbursements without
netting them. The lumpy flag leaves the original bucket intact.

Amounts stay decimal through SQL, planning and CSV. [HTTP responses](wire.py) carry decimal
strings. The browser uses Decimal.js until display or charting. Beancount renders cents.
Set `funding_accounts` to map Plaid accounts to ledger accounts. Unmapped accounts use
`Equity:Unlinked`.

## Run against a Plaid mirror

Set the variable named by `source.database_url_env` to a read-only PostgreSQL URL. For the
cluster mirror, use the [Plaid read-only role](../../cluster/k8s/agents/plaid-mcp/README.md#storage)
and the `DATABASE_URL` key of `plaid-mcp/plaid-mcp-db-readonly`. For an authorized local session,
keep `kubectl -n plaid-mcp port-forward svc/plaid-mcp-db-rw 15432:5432` running and direct
the connection to the local forward. Keep credentials out of the command line and YAML.

Use an absolute path to a complete config with its referenced files available. The combined
dev server defaults to the public fixture, so pass the private config explicitly.

```bash
bb run //finance/augur:dev -- --config "$AUGUR_CONFIG_PATH"
```

Without a budget block the [API](../augur/README.md#deployment) returns HTTP 400 on budget
requests. With the block present, a missing database URL stops startup.

To render and validate a local ledger without publishing it, choose a private output path
and run the exporter’s `render` command. Its separate `sync` command can commit and push.

```bash
bb run //finance/beancount_export:export_ledger -- render --config "$AUGUR_CONFIG_PATH" --out "$LEDGER_PATH"
```
