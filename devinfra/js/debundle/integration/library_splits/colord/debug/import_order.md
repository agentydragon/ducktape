# Fixing the order of registration and capture

The [first colord run](https://app.buildbuddy.io/invocation/f8ba0973-4f00-4a0b-a505-dd515e11764d)
passed with inferred imports. That policy can hide a mistake in a negative
test. In the [small registry example](../../../../operations/fixtures/cli/initialization_registry/),
the entry exports a snapshot of a parser. Reading the property before the
installer writes it would export `undefined`.

[Changing only `import_order`](https://app.buildbuddy.io/invocation/ce49ec0b-4196-4556-8bf7-c33893bc815f)
still let the capture module import the installer. Inspecting the emitted
request order explained why the split was safe: evaluation follows imports
before running the importing module.

Pin both readers' `imports` to the registry and change only the entry's
`chunk_imports` between the two specs. Omit `imports` on the registry itself:
the [module reader](https://app.buildbuddy.io/invocation/dc4143f6-4c35-4926-bfd0-426ceb393dc1)
rejects `imports: []`. The [two tests](../../../../operations/tests/corpus/corpus_initialization_test.mjs)
check the public parser on the safe order and require a schedule refusal
with no output on the reversed order.
