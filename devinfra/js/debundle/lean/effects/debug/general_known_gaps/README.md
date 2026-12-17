# Known limits of the general rules

[`cases.mjs`](cases.mjs) has a program for each place where the analysis lets a standard function do more than its row says, or runs a rule with less than the language does. Each is accepted in an order that Node runs differently. From `effects`:

```bash
CASES=debug/general_known_gaps/cases.mjs node run.mjs
```

Every `FAIL … WRONG ACCEPT` is a known limit. Move a fixed case to [the general regressions](../../cases_general.mjs).

The remaining case is Node's `console.log({ nested: obj })` when `obj` has a `util.inspect.custom` method. The summary says the console keeps nothing, but Node can call the method at any depth. Browsers do not call it. A conservative rule could treat an argument that reaches such a hook as a call into the world.

The array cases now run as general regressions. The [intrinsic rows](../../../x/translation_validation/Intrinsics.lean) distinguish methods that use `ArraySpeciesCreate` from statics that can construct their receiver.
