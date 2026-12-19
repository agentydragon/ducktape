# Known Operations cases

Run these from the repository root. The observations below are for
[f3ef82896b73](https://github.com/agentydragon/ducktape/commit/f3ef82896b73eae3818c90445e75b025095cef9e).
Keep the [smallest public inputs](../../../docs/bug_reproductions.md) and
link the passing test here when a fix lands.

## Safe splits the checker refused at f3ef82896b73

### Move the writer of an initialized constant

In [literal.mjs](../fixtures/cli/bindings_initialized/literal.mjs),
`initial` is already 1 when the client calls `write()`. The assignment
throws `TypeError` and leaves `initial` at 1. Moving only
[the writer](../fixtures/cli/bindings_initialized/modules/main/writer.yaml)
should preserve both observations.

```sh
p=devinfra/js/debundle/lean
fixtures="$PWD/$p/operations/fixtures/cli"
spec="$fixtures/bindings_initialized"
scratch=$(mktemp -d)
bb run "//$p:operations" -- \
  --deployment "$fixtures/deployment.json" --lower-all --renames=off \
  --spec-config "$spec/config.yaml" --modules-root "$spec/modules" \
  --chunk main=literal.mjs "$spec/literal.mjs" "$scratch/out"
```

The [original strict check](https://app.buildbuddy.io/invocation/9939976b-283e-437a-b1dd-3a4dc178d627)
stopped at operation 1: `unit 1 would introduce an assignment to imported binding initial`.

**Fixed for the isolated literal writer.** The [binding regression](../corpus_bindings_test.mjs)
uses [config.yaml](../fixtures/cli/bindings_initialized/config.yaml) to move only
`write`. It checks that the entry re-exports the function from `main/writer.mjs`,
then calls the original and split versions and checks the exception and value.
Run `bbr test //devinfra/js/debundle/lean/operations:corpus_bindings_test`.
The mutable control still requires refusal without output because the original
write succeeds. The [raw closure counterexample](const_writer/README.md) still
applies before [common lowering](../../SPEC.md#acceptance).

### Move a calculation ahead of an independent initializer

The [four arithmetic and call cases](plain_clients/known_numeric/README.md)
keep the local binding with its reader. Strict startup stops because the
checker proves only `up-to-stop`. Promote each fixed layout into the
[arithmetic corpus](../corpus_arithmetic_test.mjs) with `runSpec` and
renaming off. Check the requested owner and compare both entries to the
listed values using `assert.deepStrictEqual` so that `-0` differs from
`0` and `NaN` compares equal to itself.

## Preview compatibility when migrating batch checks

In the [WeakMap batch](../Operations/RetainedSelectionTest.lean), requesting
`key.mjs` then `alias.mjs` gives the plain and retained plans the same
evaluation order. The batch installs with an `up-to-stop` guarantee and
keep-going records the move. Requiring `PairedComparison.certify` here
would reject the plain plan and lose an existing preview.

The [CLI regression](../retained_requests_test.mjs) checks both modes.
Strict startup refuses without writing output even though the source
finishes normally. `--placement-only` emits an importable preview, reports
`up-to-stop` and omits `certificateStartup`.

## Defect in an unmerged candidate

The [raw closure mismatch](const_writer/README.md) concerns the evidence
for the writer split. Replacing the imported assignment target with a local
one in the checked function body hides a difference in stored code.
Matching calls alone cannot justify that rewrite. Check the actual function
read back from disk when proving a replacement rule.

## Confirmed public behavior mismatches

None of the refusals above produced a certified split with different public
behavior. If one does, record the accepted verdict and the first public
operation whose result, exception or effects differ. Follow the
[live alias test](plain_trust/live_alias_test.mjs): compare fresh entries
after the same writes as well as at startup. Assert the required behavior
in the regression, never the observed bug.
