---
name: current_state
description: >
  Remove legacy leftovers of every kind from Ducktape so the repo describes only what runs now:
  databases and migrations (squashed into baselines), stored and wire formats, APIs, code, config,
  infrastructure, UI, tests and docs. Decides what is safe from
  each app's Compatibility section plus live cluster evidence, and opens PRs tagged #current-state.
  Where no policy covers a promising removal, opens a proposal PR that states the unknowns.
  Use when asked to drop legacy, squash migrations, clean up after a rollout, or sweep an app.
---

# Reduce the repo to its current state

Delete whatever exists only for a past version. An app's `## Compatibility` section says when that is allowed;
live evidence says whether it has happened. Where no section covers a removal that looks worthwhile, open a
[proposal](#proposals) rather than skipping it. Open PRs without asking. Never merge them.

The section format and the `on rollout` and `fast` cuts are defined in the
[root README](https://github.com/agentydragon/ducktape/blob/devel/README.md#compatibility).
For work that is only about size or duplication, use `trimcode` instead.

## 1. Scope and existing PRs

Take the apps the user named. For a full sweep, take every app, with or without a section
(`rg '^## Compatibility' -g README.md` lists the sections). Cleanups in an app without one are
[proposals](#proposals).

Then look at what is already in flight, before searching for candidates:

- **Our open PRs** (`is:pr is:open label:current-state`). Finish these first: rebase, fix CI, refresh evidence, and read
  the results of any [Action requests](#ask-through-agentplane) they were waiting for.
- **Our PRs closed without merging.** Read why. Don't propose the same thing again unless the reason is gone.
- **Any other open PR** touching the same files or migration directory, whoever wrote it. Don't duplicate its
  removals. If it adds a migration or still needs the old form, wait for it and say so.

GitHub search ignores `#`, so search PRs by label. Find merged work with `git log --grep='#current-state'`.

## 2. Find candidates

Anything in the repo can be a leftover. In a sweep, look at every area; the examples are not limits:

- **Databases:** columns, tables, indexes, enum values, views, triggers, functions, migrations, backfills.
- **Formats:** stored JSON and protobuf, files, object keys, cache entries, queue and event payloads, cookies, tokens.
- **APIs:** HTTP routes, RPCs, MCP tools, webhooks, CLI commands and flags, and their fields, versions and clients.
- **Code:** branches, shims, adapters, feature flags, unused modules and dependencies.
- **Config and infrastructure:** settings, environment variables, secrets, manifests, CRD fields and versions, RBAC,
  Terraform `moved` and `removed` blocks, CI jobs, images, Nix options.
- **UI:** views of retired data, browser storage keys, redirects.
- **Tests:** fixtures, snapshots and cases for old forms.
- **Docs:** READMEs, specs, plans, runbooks, comments, prompts, skills, dashboards and alerts.

Ways to find them:

- `CLEANUP(` tombstones whose gate is now met.
- Words such as `legacy`, `compat`, `deprecated`, `older`, `previous image`, `rollback`, `fallback`, `for one release`.
- Shapes no word marks: readers that accept two forms, dual writes, optional fields always set, enum values nothing
  writes, unused proto fields, aliases and redirects, settings or flags with one value everywhere,
  compatibility views and triggers, upgrade tests for migrations that already ran.
- Tests that something removed stays removed: a deleted route returns 404, an old field, setting or flag is absent or
  rejected, an old name isn't in a schema, manifest or source file. Delete these immediately; they need no cut and no
  evidence from section 3. Keep tests of a rule that holds today: access and approval boundaries, no leaked secrets,
  rejecting unknown input in general. If one test does both, keep the current rule and drop the old name. Policy:
  [Removed stays removed](https://github.com/agentydragon/ducktape/blob/devel/STYLE.md#testing).
- Migrations after the baseline, and finished background migrations.
- Workarounds for bugs that are gone, ours or upstream: dependency patches, version pins and holds, retries, special
  cases, disabled features, manual recovery steps. Search for `workaround`, `HACK`, `upstream`, `until`, issue links
  and `third_party/**/*.patch`; check `upstream-waiting` issues. Version bumps are the best lead: for each dependency,
  tool, image or chart bumped since the workaround was added, read the changelog for its fix.
- Debug notes, scripts, extra logging and `debug/` reports for bugs that are fixed.
- Docs, comments, plans and dashboards that describe any of the above.

"Legacy" is not always ours to remove. Leave upstream protocols' own legacy modes, formats in files or archives that
outlive a deployment, vendored `third_party/` code (our own patches there are fair game), `archive/` and
`props/specimens/`. Check callers in `agentydragon/gaffer-private` too; if you can't read it, say so in the PR.

## 3. Prove the cut has passed

For each candidate, name the commit after which nothing needs the old form. That is usually the one that moved the
last reader or writer, not the one that added the new form. Then check every place under **Runs** and **Outside**.

Look things up instead of asking the user or listing them as unknowns, including where an app without a section runs.
The cluster, its databases, Pod logs and files, and the user's machines can all be queried. If your own `kubectl` or
network can't reach something, [send an Action request](#ask-through-agentplane). It is an unknown only once every
route has failed or been denied.

**Images.** Ducktape tags end in the commit they were built from. Drop the `select` to see third-party versions:

```bash
kubectl get pods -A -o json | jq -r '.items[] | .metadata as $m
  | .status | (.containerStatuses[]?, .initContainerStatuses[]?) | select(.image | test("/ducktape/"))
  | [$m.namespace, $m.name, (.image | sub(".*/"; "")),
     (.state.running.startedAt // .state.terminated.finishedAt // "waiting")] | @tsv'
kubectl get cronjobs,deployments,statefulsets,daemonsets -A -o wide   # also shows workloads with no Pod now
kubectl get providers.pkg.crossplane.io,functions.pkg.crossplane.io,configurations.pkg.crossplane.io
kubectl get kustomizations.kustomize.toolkit.fluxcd.io -A   # commit of the applied manifests
kubectl get helmreleases.helm.toolkit.fluxcd.io -A          # chart versions
git merge-base --is-ancestor <commit> <image-commit>   # run `git fetch --unshallow` first in a shallow clone
```

- Check Pods, not Deployment specs: a stuck rollout leaves old replicas serving. Some sidecars, such as Agentplane's
  egress sidecar, are init containers.
- No Pod is not proof that nothing runs: a workload may be suspended, scaled to zero or created on demand.
- For CronJobs, check both the current template and the last successful Job.
- An app's images differ in age. An image is rebuilt only when its contents change, so an older tag may still be
  current. If it fails the ancestor check, read the code at its commit to see whether it needs the old form.
- `startedAt` is when this container started. A restart makes the rollout look newer than it is, never older.

**Use.** For `fast`, find real requests or job runs on the new version over about two hours, in logs, metrics or
stored rows. Uptime and `/healthz` are not use. Logs also show whether an old route, flag or client is still used, but
only since they begin: note the oldest line, and that a restart loses earlier ones.

**Database version.** If the service migrates at startup, or refuses to start on the wrong schema, a Ready Pod proves
its image's migrations ran. Otherwise read the ledger or the migration Job's result. Background migrations also need
`finished_at`.

**Stored data.** Before removing a reader, count rows still in the old form, and find the newest one: zero means the
reader can go, an old newest row means only a conversion or an approved loss remains, a recent one means something still
writes it. A column that is no longer written can still hold data; say what is lost by dropping it.
[Query the database](#query-a-database) to find out.

**Fixed bugs.** A closed issue is not proof. Find the release or commit with the fix and check that every place the
workaround serves runs it. Then remove the workaround and run the original reproduction or a test that hits it. If you
can't reproduce the bug's conditions, open a proposal. A cluster workaround also needs the fixed version `on rollout`.

**Installed tools.** Date the pin from `git log -G'<name>' -- nix/artifact-pins.json`. The pin says what should be
installed; [ask the machine](#ask-a-machine) what is, whether it has been used, and whether old files or state remain.

Never infer that the cut passed from the merge date. If the evidence shows something still needs the old form, or the
declared time isn't up, report the candidate as waiting. If you can't get the evidence, open a proposal. An unanswered
Action request is not an unknown yet; it is waiting.

### Ask through Agentplane

Agentplane Actions reach what your session can't, from any session with its MCP tools or CLI:

| Question                                              | Action                                                                                                                                     |
| ----------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Rows left in an old form, schema version              | `kubernetes_admin/pods_exec` with `psql`                                                                                                   |
| Applied Terraform state, such as `moved` or `removed` | the same, on `tofu-state-db-ovh`: database `tfstate`, table `main.states`; select only resource types and names, since state holds secrets |
| Shape of a mounted config or Secret                   | `kubernetes_admin/pods_exec`                                                                                                               |
| Pod logs, including the `previous` container          | `kubernetes_admin/pods_log`                                                                                                                |
| Installed versions, run logs, leftover files          | `ssh/exec` on Wyrm2, Rugged, Atlas or the home switch                                                                                      |

Use `list_actions` for others. The operator approves most requests, so first use what needs no approval:

- Your own `kubectl`. `kubectl auth can-i get pods --subresource=log -n <namespace>` tells you whether it can read logs.
- Evidence that already exists:

  - `#current-state` PRs record request IDs and results.
  - Sessions with the same Agentplane Identity can read each other's requests. `agentplane actions requests` lists
    them; the MCP tools have no list, only `get_action_result` by ID or key.
  - Other Identities' requests are in the `actions` database of the `postgres` cluster in `agentplane-staging`, tables
    `action_request` and `action_execution`. Reading it is itself a `pods_exec` request. List titles first, then ask
    for only the `arguments` and `result` you need:

    ```sql
    SELECT r.id, e.completed_at, r.state, r.action_group, r.action_name,
      coalesce(r.arguments->>'namespace', r.arguments->>'host') AS target, r.title
    FROM action_request r LEFT JOIN action_execution e ON e.request_id = r.id
    WHERE (r.action_group, r.action_name) IN
      (('kubernetes_admin', 'pods_exec'), ('kubernetes_admin', 'pods_log'), ('ssh', 'exec'))
    ORDER BY r.created_at DESC LIMIT 50
    ```

Past results are dated by `completed_at`. A series shows a trend. A count of zero stays valid only if nothing could write
the old form after it; "rows exist" or a failed count from before the cut proves nothing now.

For every request:

- Only read. Return counts, dates, names, versions and schema facts, never secrets or personal data. For a config or
  Secret, print only the key names you need. Don't list processes with their arguments or environment: they hold
  credentials. `pods_log` can't filter, so keep `tail` small and don't copy log lines into PRs.
- Say in the description what comes back and which removal it decides.
- Put every question about one database or machine into one request, and send all requests at the start of a sweep.
- **Approval can take hours.** Don't wait or resend; carry on with other work. The command runs when approved, so print
  the time with the answer. A Pod may be gone by then, or no longer be a replica.
- Write the request ID and key into the PR, or into your report if there is no PR yet. The PR stays a draft that says
  what it is waiting for.
- **Check open requests every time you wake up**, whatever woke you: a merge, CI, a comment or a timer. Use
  `get_action_result`, then update the PR. A denied request means no; don't ask again in another form. If the Pod was
  gone, send a new request. Cancel requests you no longer need with `cancel_action_request`.

#### Query a database

Find a replica with `kubectl get pods -n <namespace> -L cnpg.io/cluster,cnpg.io/instanceRole` and the
database name in the app's manifests. Then call `request_action`:

```json
{
  "idempotency_key": "current-state-<app>-<question>-<date>",
  "action": { "group": "kubernetes_admin", "name": "pods_exec" },
  "title": "Count <app> rows still in the old <form>",
  "description": "One read-only SELECT on a replica: <what it returns>. Decides whether <removal> is safe.",
  "arguments": {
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
}
```

#### Ask a machine

`ssh/list_targets` needs no approval and gives the exact `host` and `user` pairs. Use `agentydragon`; use `root` only for
what that user can't read. For example, to learn whether a tool replaced on Wyrm2 has been used and left anything behind:

```json
{
  "idempotency_key": "current-state-wyrm2-<question>-<date>",
  "action": { "group": "ssh", "name": "exec" },
  "title": "Read-only: has <tool> run on wyrm2?",
  "description": "Lists run-log dates and names of leftover <old> folders. Decides whether <removal> is safe.",
  "arguments": {
    "host": "wyrm2.nebula.allegedly.works",
    "user": "agentydragon",
    "timeout_seconds": 60,
    "command": "date -u +%FT%TZ; readlink -f \"$(command -v <tool>)\"; ls -lt ~/.local/state/<tool> | head -5; timeout 25 find ~/.cache/<dir> -maxdepth 4 -name '<old>*' -prune; echo \"find exit $?\""
  }
}
```

- SSH gives a non-login shell, so `PATH` may lack the tool. Not found there doesn't prove it isn't installed.
- Bound every `find`, and print its exit code: an empty list from a search that timed out proves nothing.
- Rugged is a laptop and may be offline. That is waiting, not an answer.
- GPD has no SSH target. Check each machine under **Runs**; one machine doesn't speak for the others.

### Proposals

A proposal is a removal that looks like a good idea but lacks a declared policy or a piece of evidence. Typical cases:
the app has no section, its section doesn't cover this form or says to ask, or you can't see a place that might still
use it.

Open one when the old form has a real cost, everything you could check says it is unused, and a wrong guess is
recoverable. Do all the checks above that you can; an unknown is something you tried to find out, not something you
skipped. If a wrong guess would destroy user-authored or unrecoverable data, ask instead of opening a PR.

- Prefix the title with `[Proposal]` and open it as a draft, in its own PR, so it doesn't hold up a removal the policy
  already allows. Use one PR per open question.
- Start the description with **Assumptions and unknowns**: what you assumed, what you couldn't check and why, what
  breaks and for whom if you are wrong, and what the user could check or tell you to settle it.
- Say why the removal is worth it.
- Include the `## Compatibility` section or line that would allow it, so merging also records the policy. Write only
  what this removal needs, and don't present your guesses as the owner's rules anywhere else.
- If the user closes it, record the reason under **Keep** or **Outside** in the next PR for that app.

## 4. Remove

Delete the whole path: reader, writer, field, setting, manifest, metric, test, fixture, tombstone and docs. Keep a
test only if it still covers current behavior, and don't add one asserting that the removed thing is gone. Reserve retired proto numbers and names.

**Order.** Old and new replicas overlap during a rollout, so a removal can itself need two releases. Stop using a
column in one PR; drop it in a new migration once that PR is `on rollout`. The same goes for an RPC or setting:
callers first, then the server. Follow the app's own rollout rules where they need more steps; Haku Console's ORM
columns take [three releases](https://github.com/agentydragon/ducktape/blob/devel/cluster/k8s/haku/console/README.md#rolling-release-compatibility).
Open only the PR that is safe now. Leave a `CLEANUP` tombstone for the next step
only if it can't go out yet.

**Data.** Dropping an old form is fine once its data is converted or named as expendable. Anything under **Keep**, or
user-authored and not recoverable, stays.

### Squash migrations

Squash when at least three migrations follow the baseline, or when any of them keeps old code or tests alive. Include
only migrations already applied everywhere the app runs. Leave newer ones as separate files.

1. Keep the version the database is already at, so it skips the baseline:
   - **Goose:** `000NN_baseline.sql`, where `NN` is the last squashed version.
   - **Alembic:** one file with the last squashed `revision` and `down_revision = None`.
   - Keep the history table and lock. Never edit or stamp a live ledger.
2. Write the baseline [for people to read](#readable-baselines), using a dump of a fresh database built by the old
   chain as the reference, not as the text. Include what a schema dump leaves out: rows the migrations inserted,
   grants, publications and extensions.
3. Build one fresh database from the old chain and one from the new. Compare their dumps, ignoring random keys, and
   compare the seeded rows. They must match.
4. Test a fresh install, and a database at version `NN` that already has rows: startup must change nothing.
   An older populated database must fail with a clear error.
5. Delete migration helpers, upgrade tests and finished background jobs the chain needed. Update baseline tables and
   any prose naming old versions. For Agentplane, follow its
   [baseline](https://github.com/agentydragon/ducktape/blob/devel/agentplane/postgres/migrate/README.md#schema-changes-and-baselines) and
   [background migration](https://github.com/agentydragon/ducktape/blob/devel/agentplane/postgres/background/README.md#squashes) rules.
6. Name the last commit with the old chain in the PR. Restoring an older backup needs it.

Recheck open PRs for new migrations just before pushing.

#### Readable baselines

A baseline is the schema's source code. It should read as if someone had designed the current schema today, not like
`pg_dump` output or a mechanical translation of it. The comparison in step 3 makes rewriting safe.

- **Group by subject.** Keep each table's columns, constraints, indexes, functions and triggers together, in dependency
  order. Move a foreign key out of its table only to break a cycle.
- **Use the short form.** Inline primary keys, `NOT NULL`, `UNIQUE`, `REFERENCES` and `DEFAULT`. Write `CHECK` as a
  person would: `kind IN ('a', 'b')`, not `((kind = ANY (ARRAY['a'::text, 'b'::text])))`. Drop redundant casts,
  parentheses, `public.`, `OWNER TO`, `SET` lines and clauses that restate a default.
- **Remove repetition.** In Alembic, use Python: functions per area, helpers for repeated columns and checks (`_uuid_pk()`,
  `_timestamptz("created_at")`, `_nonempty("title")`), loops for triggers that differ only by table, and
  constants for shared enums. In SQL, use domains or shared trigger functions only where the schema already has them.
  Stop where a helper is harder to read than the lines it replaces.
- **Don't import live models.** The baseline must not change when the ORM does.
- **Comment the why** of a surprising constraint or trigger. Leave out the schema's history.
- **Drop leftovers first.** Unused objects, and names that only reflect history (`haku_0113_...`), go in a normal
  migration that is `on rollout` before the squash. Don't add code to a baseline just to preserve them.

If step 3 finds a difference, fix the baseline; don't loosen the comparison. An existing baseline that reads like a dump
is also a candidate: rewrite it in place at the same version, with the same checks.

### Docs

Rewrite docs, comments and runbooks to describe the present. Delete finished rollout steps, rollback notes for
versions past the cut, "used to" and "no longer" prose, completed plans, resolved investigations and notes on bugs that
are gone. First move any constraint or warning that still applies next to the code it protects. If a removal
settles an `upstream-waiting` issue, link it in the PR. Operator holds in plans stay until the operator lifts them.

## 5. Open PRs

One app per PR. Put squashes and data drops in their own PRs; group small removals as separate commits.

Mark every PR in both places, because this repo's squash merges copy the PR description and not the commit messages:

- **Commits:** trailer `Goal: #current-state`.
- **PR:** `#current-state` on its own line in the description, and the label `current-state`. Create the label if it
  is missing.

The description states:

- what went, and which cut applies;
- the evidence, with the time you checked it: images, use, database version, row counts, Action request IDs;
- data lost, if any, and the last commit that could read the old form;
- for a proposal, its assumptions and unknowns, first;
- how to recover if it goes wrong, which may be a forward fix rather than a revert;
- what you left out and why, including anything you could not check.

Put `[Data drop]` or `[Ordered rollout]` in the title when it applies. Refresh the evidence if the PR waits longer
than a day or something is rolled back.

## 6. Report

Ask the user only for decisions, and for facts no query can reach, such as what is registered in a third party's
console. Before listing a question, name the query that would answer it; if there is one, send it and report the item as
waiting. Give each remaining question your recommendation.

Per app, list the PRs opened or updated, with each proposal's main unknown, candidates still waiting with the condition and earliest time each could
pass, and questions for the user. Record answers about an app's cut in its `## Compatibility` section.
