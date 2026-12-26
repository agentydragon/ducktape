# Where a strict authored split gets its guarantees

Consider a provider with two zero-valued exports. A wrong alias can pass a startup value comparison and expose the wrong binding after the first write. The checker compares **names and cell addresses**. The [Node test](live_alias_test.mjs) exercises the consequence through the public entry point.

## From the request to the published files

1. **Inputs.** The [CLI launcher](../../../launcher.sh) runs [`debundle_core`](../../../BUILD.bazel). The [Bazel action](../../materialize.bzl) passes the same binary a sorted manifest of declared YAML files via [materialize.py](../../materialize.py). The driver checks exit status, verdict status and entry existence. [Main.lean](../../Cli/Main.lean) loads the authored tree and runs `runAuthored`. Strict mode disables stand-ins. This example uses static modules, fixed binding selectors, no renames and no partial success.
2. **Source graph.** [ModuleFiles.loadModule](../../../EsmSplit/ModuleFiles.lean) and [discover](../../../checker/Checker/Discover.lean) read the entry and reachable imports. [GraphModule.fromAST and GraphInput.push](../../../checker/Checker/Graph.lean) check source units and call [LinkedInput.decodeOperationsModule](../../../EsmSplit/CoreJS/Modules/LinkedInput.lean). The source and staged files share the [NativeJs parser and resolver](../../../native_js/NativeJs/Input.lean). A mistake common to both readings can survive comparison.
3. **Placement.** For these selectors, [SelectorResolution](../../../checker/Checker/Selector/Resolution.lean) resolves and certifies claims. `applyResolved` runs `SelectorReadback.execute` and `SelectorRealization.planEdits`, then checks coverage, agreement and retention. `GraphPart.build` rejects imports that overlap the writes to free variables found by [summarizeUnit](../../../checker/Checker/Move.lean). Separately, the [resolver](../../../native_js/NativeJs/Resolve.lean) records writes to imported names even in bodies opaque to CoreJS. Keep the staged write check.
4. **Linking.** The graph installs templates and [links the candidate](../../../EsmSplit/CoreJS/Modules/LinkWorld.lean) with cached declarations and fresh scopes. [Program.scopes](../../../EsmSplit/CoreJS/Modules/ProgramLink.lean) follows named imports and local export lists to declaration cells. [EntryExports.resolve](../../../EsmSplit/CoreJS/Modules/EntryExports.lean) reads the resulting environment. The [comparison of the two orders](../../ALGORITHM.md) covers the entry namespace. `checkPublicExports` covers the remaining original modules. `PreservesPublicExports` gives a permutation of public name/address pairs. Unique public names make lookup invariant under that permutation.
5. **Startup.** `ReportSink.checkRun` requires a reference run that completes in an admitted world. The comparison holds in every world and at every step bound, so the run also describes the reinstalled program, including the state before the job drain. The witness has a particular world and fuel.
6. **Publication.** `certifyOutput` checks the staged file set. It compares unchanged bytes against the source and can reuse the source parse. It reparses changed files and compares them with the planned ESTree. `publish` restores names, rejects imported writes and [checks the decoded CoreJS program](../../../EsmSplit/CoreJS/Modules/ConstructedOutput.lean). [SelectorRealization.stage](../../../checker/Checker/Selector/Realization.lean) checks physical and restored declaration slots, freshness and routes. `NamedSlices.deliver` checks delivery and `staged.files` supports reinstallation. Only success promotes the directory by rename.

Applying the Lean result to JavaScript requires trusting the input paths and bytes, YAML decoding, parsing, scope resolution and lowering into CoreJS. It also assumes that the model describes the relevant JavaScript behavior and that the compiler, runtime and filesystem execute the checks faithfully. The startup witness alone says nothing about arbitrary later Node clients.

## What can be shared

- The specification and indexed linker share one recursive walk in `Program.resolveImportCellWith`. It tries the local cell first, then follows the matching import with a bound of one plus the total export count. [AliasResolution](AliasResolution.lean) contrasts a valid chain revisiting a module with a cycle revisiting the same export. The `scopes_eq_indexedScopes` theorem covers failures too. The compiler uses it to build one frame index per link.
- `Main.graphOutput` repeats [GraphRealization.restore](../../../checker/Checker/Graph/Realization.lean). The next small change is to call it from `graphOutput`. Removing the second decode would also require aligning source nodes and paths, pinned modules, profile, import assumptions and stand-ins. Keep the physical slot checks even with a shared decode. Name restoration can hide which spelling was printed.

## Reproduce

```sh
bbr test //devinfra/js/debundle/cli/examples/plain_trust:all
```

The action moves `left` and `writeLeft` together. Acorn checks both declarations and the assignment in `provider/cell.mjs`. Node loads the original and emitted entry points separately. Reads go through a relay and setters come directly from the provider. The two live values must change independently while the startup snapshot stays zero.
