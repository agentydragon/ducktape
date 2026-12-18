# Cost of checking complete yaml and Zod bundles

At `4aeb3aa2ea359d3c9f2362cd0ca200deb46fa974`, the strict CLI checked the complete
yaml 2.9.1 reshuffle in **810 ms** with the ECMAScript premise. With the same
arguments, Zod 4.6.7 stopped during reference startup on
`Error.captureStackTrace`. The existing Zod fixture supplies additional realm
assumptions; under those assumptions the same bundle and placement passed in
**1,580 ms**. The latter measures a conditional certificate. It does not
establish that the bundle has host-independent startup.

| Bundle | Reference assumptions | Strict result                                       | Median wall (range), ms | Median peak RSS, MiB |
| ------ | --------------------- | --------------------------------------------------- | ----------------------: | -------------------: |
| yaml   | CLI defaults          | Reference stopped at `Object`; no output            |           592 (583–662) |                 76.9 |
| Zod    | CLI defaults          | Reference stopped at `Object`; no output            |         989 (895–1,032) |                100.6 |
| yaml   | ECMAScript            | Accepted; 74 modules                                |           810 (793–913) |                 85.1 |
| Zod    | ECMAScript            | Reference stopped at `captureStackTrace`; no output |       1,034 (852–1,268) |                 99.1 |
| Zod    | Stock Zod fixture     | Accepted; 28 modules                                |     1,580 (1,532–1,636) |                121.8 |

**Where to look next:** checking the preferred batch was the largest timed
stage on both accepted paths: 284 ms for yaml and 324 ms for Zod. For comparison,
yaml took 59 ms to resolve selectors and 92 ms to decode and check the emitted
tree. Zod took 245 ms and 200 ms respectively. The ECMAScript-only Zod run
already spent 311 ms checking the batch before it refused startup. To investigate,
time the ordinary batch, the optional source-order proposal for the same owners,
and the final check of that proposal separately inside `SelectorReadback.executePreferred`.
The aggregate does not tell us whether a second check ran or which subcall
dominated. Keep the original refusal and final checked layout when comparing changes.

## Repeating the measurement

1. At the commit above, use the entry bytes and authored YAML from
   `//devinfra/js/debundle/lean/integration/library_splits:{operations_yaml_test,zod_split_test}`.
   The yaml bundle is 103,834 bytes (SHA-256
   `c63ef1b6ffb75c99c50206a440339617d53ead07f3d59e1f3bacdce30c5de392`);
   Zod is 462,048 bytes
   (`f0fb4c3ef54c834dae1caf457473e8c4fbd3626f6ebec5b93f6fe4d6f44ad165`).
2. In a scratch copy of the harness, use `--renames=off` in
   `operations_ladder/replay.mjs`. Keep the config, modules root and chunk binding
   fixed. Pass either no host flags, `--host-promise ecmascript`, or the exact
   `zodHost` arguments from `library_split_test.mjs`. Use one complete batch.
3. Run the built `operations_core` from the test runfiles with
   `MIMALLOC_ALLOW_THP=0`, removing the output directory before each run. Time
   from child launch through exit with a monotonic clock. On Linux a fresh
   Python wrapper per trial can read `getrusage(RUSAGE_CHILDREN).ru_maxrss` in
   KiB after waiting for the CLI. Exclude building, bundling, the wrapper's own
   startup, the Node consumer and hashing. Discard one warm-up; take five fresh
   processes per profile (three for CLI defaults).
4. For stage attribution, alternate the unchanged binary with a scratch binary
   that writes monotonic milliseconds to stderr at stage boundaries. The batch
   interval in `Main.applyResolved` begins just before `executePreferred` and
   ends before `Receipt.checks`. Verify that every plain and timed run with the
   same profile produces the same stdout, exit status, and emitted paths and
   bytes, or no output on refusal. Use the unchanged binary for total wall and
   RSS. Stage medians come from the timed binary; RSS is per process and cannot
   be attributed to a stage here.

The existing Node consumers compared parsing, serialization and round-trip
behavior for yaml and validation results and errors for Zod on the two accepted
profiles. These numbers are measurements on Linux remote executors, not timing
thresholds or assertions that a particular refusal must persist.
[ECMAScript and stock-profile runs](https://app.buildbuddy.io/invocation/a23ace0a-c04a-48f8-8288-e15d389032af);
[CLI-default runs](https://app.buildbuddy.io/invocation/60996e9b-23a3-4c4e-a8e8-341ea89f77c4).
