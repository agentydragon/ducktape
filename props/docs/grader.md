# Snapshot grader

When the backend has a `grader_model` configured, `GraderSupervisor` maintains
one grader Pod per snapshot on the built-in grader image. The Props deployment
manifests are currently suspended; this describes the controller contract when
the deployment is active.

## Pending work

[`grading_pending`](../db/models.py) contains critique-issue and ground-truth
occurrence pairs without a grading edge. [`clustering_pending`](../db/models.py)
contains critique issues without a cluster. The grader drains both kinds of
work, then sleeps. It rechecks pending state before sleeping and wakes on
relevant `pg_notify` events.

Each completed grading edge records zero credit for a non-match or positive
credit for a match. Edges persist the work already done, so the grader can
restart after a context-length overflow and skip completed pairs. Ground-truth
and critique changes update the pending views; there is no separate grading
version number.

## Pod lifecycle and recovery

`GraderSupervisor` reconciles desired snapshots against Pods returned by the
runtime. It adopts a healthy Pod after backend restart, starts a grader where
one is missing, and reaps duplicate, orphaned, terminal or wrong-image Pods.
Startup, snapshot creation, built-in image changes and a periodic backstop
trigger reconciliation; the backstop runs every 120 seconds.

Failed graders retry with exponential backoff from 2 minutes to 1 hour. Six
consecutive failures quarantine that snapshot until an operator intervenes or
the grader image changes. A context overflow is handled inside the grader loop
and does not count as a Pod failure.

Implementation: [`main.py`](../agents/grader/main.py),
[`drift_handler.py`](../agents/grader/drift_handler.py),
[`tools.py`](../agents/grader/tools.py), and
[`grader_supervisor.py`](../orchestration/grader_supervisor.py).
