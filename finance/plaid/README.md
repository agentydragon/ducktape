# Plaid

Bank data from Plaid: [`link/`](link/README.md) (account linking, webhooks and queued sync), `sync/` (daily job),
[`spend/`](spend/) (card spend dashboard and clients) and `db/` (shared schema and migrations).

## Compatibility

- **Runs:** one instance, namespace `plaid-mcp` in the ducktape cluster: Deployments `plaid-mcp` and `dashboard`,
  CronJob `sync`. Each has its own image.
- **Cut:** `fast`. `sync` runs once a day, so for code it uses, wait for one successful run of the new image.
  [Old Jobs can retry on their original image](link/README.md#webhooks-and-sync).
- **Outside:** SQL readers using `plaid_ro`: the finance agent and Haku. Check their queries before dropping or renaming
  columns.
- **Keep:** retained API responses and the history built from them; Plaid may not serve them again.
