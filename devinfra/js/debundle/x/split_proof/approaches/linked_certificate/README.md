# Retired linked-certificate approach

Kept as evidence; no shipped binary or approach depends on it.

The splitter once proved each split by evaluating the source and candidate module graphs in the Lean kernel
([#19039](https://github.com/agentydragon/ducktape/pull/19039)). Split-time proof compilation was removed in
[#20479](https://github.com/agentydragon/ducktape/pull/20479) and the certificate generator in
[#20315](https://github.com/agentydragon/ducktape/pull/20315), which kept these examples, the probe and their
axiom audit.

Sources: [`EsmSplit/Approaches/LinkedCertificate/`](../../EsmSplit/Approaches/LinkedCertificate/):

- `Proof.lean`: AST-equivalence lemmas, the `verify_linked_programs` family of `cbv` tactics and the
  `#audit_linked_programs` command.
- `Probe.lean`, `QuoteCoreJS.lean`: concrete-world probes that refute equivalence.
- `Examples.lean`: kernel-checked example splits.

Its four `lean_library` targets in the package root and `:axioms_test` are tagged `manual`, so routine CI
neither builds nor audits this approach. Build and audit it by label:

```bash
bbr build //devinfra/js/debundle/x/split_proof/approaches/linked_certificate:axioms_test_check
```

Remove the tags to put it back in CI.
