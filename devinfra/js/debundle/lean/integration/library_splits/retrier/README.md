# Retrier baseline

The input is the complete public ESM entry, `dist/retrier.js`, from
`@humanwhocodes/retry` 0.4.3, already pinned in the root lockfile. The test
checks the package export and the file hash.

Run:

```sh
bbr test --test_output=all //devinfra/js/debundle/lean/integration/library_splits:retrier_baseline_test
```

## Operations split

The [operations file](move_limits.json) extracts the three leading retry limits
into `retry-limits.mjs`. The ordinary functions, `RetryTask`, `Retrier` and
its public export stay in the entry. The same test checks the worker exports
and compares the original and published split in Node. Both fulfill a
simple task with 42. The queue control holds one task at an explicit promise
with concurrency one. The held task writes before throwing. The retry
predicate sees the same error and declines it. The next job starts, writes,
and completes with 7. Both queues and the working count end at zero.
An observed replacement for `shift` receives the original queue and the
pending count drops before the returned callback runs.

## Independent regression fixtures

The [class test](../retrytask_class_test.mjs) moves a class ahead of setup.
A deterministic clock records the field lookup, draw and timestamp for each
new instance in the original and emitted modules. With a static field the
draw runs at class definition, so Operations refuses the same move.

The [queue test](../retrier_pending_test.mjs) moves a worker class and
checks the original and emitted jobs in Node. A detached job keeps the
worker as its receiver. A throwing callback sees the updated count and the
shorter queue, propagates the exact error and leaves the next job pending.
CoreJS also runs the original fixture and checks private access on foreign
receivers. The native array control completes in Node; CoreJS stops at
`Array.prototype.shift`.
