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
  the results of any [Action requests](#query-a-database) they were waiting for.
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

For anything in the cluster, query what runs instead of asking the user or listing it as an unknown. That includes
where an app without a section runs. Only a failed or forbidden query makes it an unknown.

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
stored rows. Uptime and `/healthz` are not use.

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

**Installed tools.** Date the pin from `git log -G'<name>' -- nix/artifact-pins.json`.

Never infer that the cut passed from the merge date. If the evidence shows something still needs the old form, or the
declared time isn't up, report the candidate as waiting. If you can't get the evidence, open a proposal. An unanswered
Action request is not an unknown yet; it is waiting.

### Query a database

Use the Agentplane Action `kubernetes_admin/pods_exec` to run `psql` in the database Pod. It works from any session with
the Agentplane MCP tools or CLI. The operator approves each request, so first use anything that needs no approval,
including evidence that already exists:

- `#current-state` PRs record request IDs and results.
- Sessions with the same Agentplane Identity can read each other's requests. `agentplane actions requests` lists them;
  the MCP tools have no list, only `get_action_result` by ID or key.
- Other Identities' requests are in the `actions` database of the `postgres` cluster in `agentplane-staging`, tables
  `action_request` and `action_execution`. Reading it is itself a `pods_exec` request. List titles first, then ask
  for only the `arguments` and `result` you need:

  ```sql
  SELECT r.id, e.completed_at, r.state, r.arguments->>'namespace' AS namespace, r.title
  FROM action_request r LEFT JOIN action_execution e ON e.request_id = r.id
  WHERE r.action_group = 'kubernetes_admin' AND r.action_name = 'pods_exec'
    AND r.arguments->>'command' LIKE '%psql%'
  ORDER BY r.created_at DESC LIMIT 50
  ```

Past results are dated by `completed_at`. A series shows a trend. A count of zero stays valid only if nothing could write
the old form after it; "rows exist" or a failed count from before the cut proves nothing now.

To ask something new, find a replica with `kubectl get pods -n <namespace> -L cnpg.io/cluster,cnpg.io/instanceRole` and the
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

- Select counts, dates and schema facts, never contents, secrets or personal data. Never write.
- Put every question about one database into one request, and send all requests at the start of a sweep.
- **Approval can take hours.** Don't wait or resend; carry on with other work. The query runs when approved, so it must
  still make sense then: include `now()`, and don't rely on the Pod still being a replica.
- Write the request ID and key into the PR, or into your report if there is no PR yet. The PR stays a draft that says
  what it is waiting for.
- **Check open requests every time you wake up**, whatever woke you: a merge, CI, a comment or a timer. Use
  `get_action_result`, then update the PR. A denied request means no; don't ask again in another form. If the Pod was
  gone, send a new request. Cancel requests you no longer need with `cancel_action_request`.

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
2. Generate the baseline from a fresh database built by the old chain, not by hand. Include what a schema dump
   leaves out: rows the migrations inserted, grants, publications and extensions.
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

Per app, list the PRs opened or updated, with each proposal's main unknown, candidates still waiting with the condition and earliest time each could
pass, and questions for the user. Record answers about an app's cut in its `## Compatibility` section.
