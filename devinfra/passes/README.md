# Passes

A pass is a recurring job that an agent runs unattended on this repo. A **skill** says how to do a kind of work,
whoever starts it. A **pass** says what each scheduled run does: its range, order of work, limits and report. If a rule
would still matter when someone does the work once by hand, it belongs in the skill.

Each pass is one file here, `<pass>.md`, and may use any number of skills. It follows the rules below and states only
what differs. A scheduled pass has its own schedule and thread. The prompt says to read this README and `<pass>.md`
from `origin/devel`, and names the pass's state file.

## State file

What changes every run lives in the agent's project memory, one file per pass:

- `last_run`;
- the waiting list: work put off, its condition and the earliest time to check each;
- notes on the agent's environment, such as how to query the cluster;
- anything else the pass file asks for.

## Start

The same thread may be woken for every run. Treat each run as a new pass: reread the state file, the instructions and
the skills, and recheck PRs and live systems. Don't rely on earlier turns or a summary of them. What the user said in
the thread still applies. Fold unfinished work from an earlier run into this one.

1. Read the state file.
2. Clone the repo if it is missing; the machine may have been replaced. Fetch `origin/devel` with enough history for
   the pass's range. Before cleaning up a checkout or worktree from an earlier run, push unpushed work worth keeping.
3. Read the root `AGENTS.md` and the pass's skills from the fetched `origin/devel`.
4. Set the range the pass file defines, before searching.

## Limits

- Open fewer than 100 new PRs per run, most valuable first. Put the rest on the waiting list.
- Give each new PR its own new branch from the branch it targets, named `claude/<pass>-<topic>` with hyphens. Don't
  reuse a branch from an earlier run.
- Leave a PR alone if someone pushed to it in the last two hours. Don't rewrite a branch another person or session is
  working on.
- Never merge a PR.
- Never change the live cluster or a live database. Queries are read-only.
- Dispose of any sandbox you create. Leave others alone.
- If nothing is worth changing, open no PR.

## Finish

Update the state file on every run, including one that opened no PR. Replace old entries instead of appending a log.

Then report in the thread: the range covered, PRs opened or updated, what is waiting and on what, and questions for the
user. Include only what is new since the last report. If nothing changed, say so in one line. Leave the thread open for
the next run.

## Passes that publish a report

These rules are for passes whose result is a snapshot on the `gh-pages` branch.

- **Range:** the last seven complete UTC days, unless the pass file says otherwise.
- **Previous run:** the published report and its `manifest.json` are the record of findings and measurements. Don't copy
  them into the state file.
- **Follow up first.** Measure landed changes whose effect is still unmeasured, and answer open questions that new
  evidence can settle. New incidents may change priorities; say what you deferred and why.
- **Carry forward** open work that still merits action. Say which earlier findings were confirmed, superseded, resolved
  or deferred.
- **One report PR.** If the last run's report PR is still open, update it instead of opening another.
- **Fixes:** open a PR when the skill's evidence supports the cause and the repair. Changes to test coverage, retries,
  required checks or workflow policy go in the report as recommendations.
