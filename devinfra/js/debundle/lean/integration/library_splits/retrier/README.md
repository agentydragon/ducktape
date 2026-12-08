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

## Synchronous pending receiver

`retrier_pending_test` extracts the unchanged `#processPending` method,
the `pending` and `working` getters, and `this.#working++` from the pinned
source. The projection supplies a lexical `Math.min`, a counting `debug`
function, and an ordinary queue with its own `shift` method. A test-only
entry method calls the private method, and a detached pending arrow invokes
a small private job method on the original Retrier. The job increments
the counter and calls the supplied callback. The original async job body
is outside this projection.

Previously CoreJS deferred the private member update with
`expected an identifier` and the lexical `task?.()` call with
`unsupported optional call`. The lowerer now reuses the ordinary update
operation between a private read and write on the same evaluated receiver.
The optional call reads the lexical binding once, skips only when nullish,
and calls a present value without a property receiver.

CoreJS and Node agree that the detached job sees the original receiver and
the incremented working count. If its callback throws, the exact sentinel
escapes, the count stays incremented, and the second job stays queued.
The private method and the original getter both throw a type error on an
unbranded receiver. The model observes the error kind directly; reading
properties of modeled engine errors is outside this test.

With an actual Array queue, Node completes the same method and moves the
counts to `[1, 0]`; CoreJS stops at `host function Array.prototype.shift
is called`. The projection supplies no Promise, timer, or
pristine-global premise and makes no artifact publication claim.

## Deferred RetryTask class creation

The separate `retrytask_class_test` extracts the exact class declaration at
ordinal 7 from the pinned file. Node observes no random lookup at evaluation.
Each new instance looks up and calls `Math.random` and records the fixed
`Date.now` value. A variant with a static field observes the random lookup
and call during class evaluation.
