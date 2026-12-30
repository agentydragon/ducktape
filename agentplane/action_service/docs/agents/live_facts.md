# Look up live facts

> Read-only recipes for what a database, Pod or machine holds right now, when your own access can't reach it.

Use these instead of asking the operator for a fact a query can answer. For submitting, waiting and results, follow
`/actions/action_lifecycle.md`; this page covers only what to ask.

## Choose a route

First use what needs no approval: your own `kubectl` (`/actions/kubernetes.md` shows how to check it, including for
logs) and [evidence that already exists](#reuse-past-evidence). Then:

| Question                                     | Action                                                   |
| -------------------------------------------- | -------------------------------------------------------- |
| Rows, schema version, other database facts   | `kubernetes_admin/pods_exec` with [`psql`](#databases)   |
| Shape of a mounted config or Secret          | `kubernetes_admin/pods_exec`, [key names only](#configs) |
| Pod logs, including the `previous` container | [`kubernetes_admin/pods_log`](#logs)                     |
| Installed versions, run logs, leftover files | [`ssh/exec`](#machines)                                  |

`agentplane actions list` or MCP `list_actions` shows whether your deployment offers them.

## Rules for every request

- Only read. Return counts, dates, names, versions and schema facts, never secrets or personal data.
- Don't list processes with their arguments or environment. They hold credentials.
- In the description, say what comes back and what it decides.
- Put every question about one database or machine into one request, and send independent requests together.
- The command runs when it is approved, which can be hours later. Print the time with the answer. By then a Pod may be
  gone, or a replica may have become the primary.

## Databases

Find a replica with `kubectl get pods -n <namespace> -L cnpg.io/cluster,cnpg.io/instanceRole`, and the database name in
the app's manifests. Arguments for `kubernetes_admin/pods_exec`:

```json
{
  "namespace": "<namespace>",
  "name": "<replica Pod>",
  "container": "postgres",
  "command": [
    "env",
    "PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=10s",
    "psql",
    "-X",
    "-v",
    "ON_ERROR_STOP=1",
    "-d",
    "<database>",
    "-c",
    "SELECT now(), pg_is_in_recovery(), count(*), max(created_at) FROM ... WHERE ..."
  ]
}
```

## Configs

Print only the lines that name the keys you need, cut before any value:

```json
{
  "namespace": "<namespace>",
  "name": "<Pod>",
  "container": "<container>",
  "command": ["sh", "-c", "date -u +%FT%TZ; grep -rnoE '^[[:space:]]*\"?(<key>|<key>)\"?:' <mount path>"]
}
```

This needs a shell in the image, and a file with one key per line.

## Logs

`pods_log` takes `namespace`, `name`, `container`, `previous` and `tail` (default 100 lines). It can't filter, so keep
`tail` small and don't copy log lines into public places. Logs reach back only to the container's start: note the oldest
line before concluding that something never happened.

## Machines

`ssh/list_targets` gives the exact `host` and `user` pairs. Use the ordinary user; use `root` only for what that user
can't read. Arguments for `ssh/exec`, here to learn whether a tool has run and what it left behind:

```json
{
  "host": "<host>",
  "user": "<user>",
  "timeout_seconds": 60,
  "command": "date -u +%FT%TZ; readlink -f \"$(command -v <tool>)\"; ls -lt ~/.local/state/<tool> | head -5; timeout 25 find ~/.cache/<dir> -maxdepth 4 -name '<pattern>' -prune; echo \"find exit $?\""
}
```

- SSH gives a non-login shell, so `PATH` may lack the tool. Not found there doesn't prove it isn't installed.
- Bound every `find` and print its exit code: an empty list from a search that timed out proves nothing.
- A machine can be offline, such as a laptop. That is not an answer. One machine doesn't speak for the others.

## Reuse past evidence

Another session may already have asked. Results are dated by `completed_at`; several over time show a trend.

- `agentplane actions requests` lists your Identity's requests, including those of other sessions with the same Identity.
  MCP has no list; read one with `get_action_result` by request ID or idempotency key.
- Other Identities' requests need operator approval: query the Action Service's database, which on staging is `actions`
  in the `postgres` cluster of `agentplane-staging`. List titles first, then read only the `arguments` and `result` you
  need:

  ```sql
  SELECT r.id, e.completed_at, r.state, r.action_group, r.action_name,
    coalesce(r.arguments->>'namespace', r.arguments->>'host') AS target, r.title
  FROM action_request r LEFT JOIN action_execution e ON e.request_id = r.id
  WHERE (r.action_group, r.action_name) IN
    (('kubernetes_admin', 'pods_exec'), ('kubernetes_admin', 'pods_log'), ('ssh', 'exec'))
  ORDER BY r.created_at DESC LIMIT 50
  ```
