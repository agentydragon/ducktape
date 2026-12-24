import assert from "node:assert/strict";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSpec } from "../../cli_fixture.mjs";

test("moving only the literal writer preserves the initialized const and the assignment error", async () => {
  const split = runSpec("bindings_initialized", { entry: "literal.mjs", flags: ["--renames=off"] });
  assert.ok(split.verdict.moves.length > 0);
  const output = await split.importOutput();
  const writer = await split.importOutput("main/writer.mjs");
  assert.equal(output.write, writer.write);
  for (const api of [await import(split.entry), output]) {
    assert.throws(() => api.write(), TypeError);
    assert.equal(api.initial, 1);
  }
});

for (const entry of ["literal.mjs", "effect.mjs", "larger.mjs"]) {
  test(`moving a const and its writer together preserves assignment effects in ${entry}`, async () => {
    const split = runSpec("bindings_initialized", { entry, config: "together.yaml", flags: ["--renames=off"] });
    for (const api of [await import(split.entry), await split.importOutput()]) {
      let calls = 0;
      assert.throws(() => api.write(() => ++calls), TypeError);
      assert.equal(calls, entry === "effect.mjs" ? 1 : 0);
      if (entry === "larger.mjs") assert.equal(api.tail, 5);
      if (entry === "effect.mjs") {
        const sentinel = {};
        assert.throws(
          () =>
            api.write(() => {
              throw sentinel;
            }),
          (error) => error === sentinel
        );
      }
      assert.equal(api.initial, 1);
    }
  });
}

test("moving a dependency's const and writer together keeps the entry's public bindings", async () => {
  const split = runSpec("bindings_initialized", {
    entry: "relay.mjs",
    config: "relay.yaml",
    chunks: ["leaf=literal.mjs"],
    flags: ["--renames=off"],
  });
  for (const api of [await import(split.entry), await split.importOutput()]) {
    assert.throws(() => api.write(), TypeError);
    assert.equal(api.initial, 1);
  }
});

test("a moved writer can assign its parameter even when it shadows a module constant", async () => {
  const split = runSpec("bindings_initialized", {
    entry: "shadow.mjs",
    config: "shadow.yaml",
    flags: ["--renames=off"],
  });
  for (const api of [await import(split.entry), await split.importOutput()]) {
    assert.equal(api.write(2), 3);
    assert.equal(api.initial, 1);
  }
});

test("a separated writer cannot preserve a successful assignment to a mutable cell", async () => {
  const { entry, verdict } = runSpec("bindings_initialized", { entry: "mutable.mjs", expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
  const api = await import(entry);
  api.write();
  assert.equal(api.initial, 3);
});

test("a nested call must keep its original function after renaming the outer declaration", async () => {
  const flags = ["--renames=on"];
  const good = runSpec("bindings_recursive", { flags });
  const { read } = await good.importOutput();
  assert.equal(read.name, "inner");
  for (const api of [await import(good.entry), await good.importOutput()]) {
    assert.deepEqual([api.read(0), api.read(1)], [8, 8]);
  }

  const bad = runSpec("bindings_recursive", { entry: "capture.mjs", flags, expected: 1 });
  assert.equal((await import(bad.entry)).read(1), 9);
  assert.match(bad.verdict.reason, /already names/);
});

for (const [renames, name] of [
  ["off", "a"],
  ["on", "first"],
]) {
  test(`quoted aliases preserve both catchall functions with renames ${renames}`, async () => {
    const { entry, importOutput } = runSpec("bindings_catchall", { flags: [`--renames=${renames}`] });
    const rest = await importOutput("main/rest.mjs");
    const api = await importOutput();
    assert.deepEqual(Object.keys(api), Object.keys(await import(entry)));
    assert.equal(api.a, rest[name]);
    assert.equal(api.a, api.foo);
    assert.equal(api.a, api["x-y"]);
    assert.equal(api.b, rest.b);
    assert.equal(api.b, api["y-z"]);
    assert.deepEqual([api.a(), api.b()], [1, 2]);
    assert.deepEqual(Object.getOwnPropertyDescriptor(api.a, "name"), {
      value: name,
      writable: false,
      enumerable: false,
      configurable: true,
    });
  });
}

test("two providers can use the same display name without capturing an import or a parameter", async () => {
  const { entry, importOutput } = runSpec("bindings_imports", {
    chunks: ["provider=provider.mjs", "other=other.mjs"],
    flags: ["--renames=on"],
  });
  const provider = await importOutput("provider.mjs");
  const consumer = await importOutput("main/consumer.mjs");
  const api = await importOutput();
  assert.deepEqual(Object.keys(provider), ["h", "readable"]);
  assert.equal(api.x, provider.h);
  assert.equal(api.x, (await importOutput("provider/functions.mjs")).readable);
  assert.equal(api.y, (await importOutput("other/functions.mjs")).readable);
  assert.equal(api.other, provider.readable);
  assert.equal(consumer.payload, api.readable);
  assert.equal(consumer.call, api.call);
  for (const mod of [await import(entry), api]) {
    assert.deepEqual([mod.x(), mod.y(), mod.other(), mod.readable, mod.result, mod.call(5)], [7, 3, 4, 100, 14, 12]);
  }
});

test("a relay must forward the original public binding after a provider rename", async () => {
  // TODO: prove indirect export resolution follows the same live cell, then
  // require the emitted relay's h to equal the provider's h and return 7.
  const { entry, verdict } = runSpec("bindings_imports", {
    entry: "relay.mjs",
    config: "relay.yaml",
    chunks: ["provider=provider.mjs"],
    flags: ["--renames=on"],
    expected: 1,
  });
  assert.equal((await import(entry)).h(), 7);
  assert.match(verdict.reason, /unsupported re-export from another module/);
});

for (const [file, config] of [
  ["entry.mjs", "config.yaml"],
  ["entry.mjs", "structural.yaml"],
  ["unpacked.mjs", "structural.yaml"],
  ["dependent.mjs", "dependent.yaml"],
]) {
  test(`give x and y distinct owners in ${file} with ${config}`, async () => {
    const { entry, importOutput, ast } = runSpec("bindings_owners", { entry: file, config });
    const original = { ...(await import(entry)) };
    assert.deepEqual(original, { x: 10, y: 20 });
    assert.deepEqual({ ...(await importOutput()) }, original);
    for (const [owner, name] of [
      ["left", "x"],
      ["right", "y"],
    ]) {
      const path = `main/${owner}.mjs`;
      assert.deepEqual({ ...(await importOutput(path)) }, { [name]: original[name] });
      const declarations = ast(path).body.flatMap((node) => (node.declaration ?? node).declarations ?? []);
      assert.deepEqual(
        declarations.map((decl) => decl.id.name),
        [name]
      );
    }
  });
}

test("a structural selector cannot choose between identical initializers in a packed export", () => {
  const { verdict } = runSpec("bindings_owners", { entry: "ambiguous.mjs", config: "structural.yaml", expected: 1 });
  assert.equal(verdict.selectorFailure.counts.ambiguous, 1, verdict.reason);
});

test("extracting x alone would read y before its initializer in the packed export", () => {
  const { verdict } = runSpec("bindings_owners", {
    entry: "dependent.mjs",
    config: "one_from_entry.yaml",
    expected: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("a single owner may take both bindings in a destructuring declaration", async () => {
  const { importOutput } = runSpec("bindings_owners", { entry: "pattern.mjs", config: "one.yaml" });
  assert.deepEqual({ ...(await importOutput("main/left.mjs")) }, { x: 10, y: 20 });
});

test("moving the whole try places both initialized vars in the same owner", async () => {
  const { entry, importOutput } = runSpec("bindings_owners", { entry: "block.mjs", config: "one.yaml" });
  for (const mod of [await import(entry), await importOutput(), await importOutput("main/left.mjs")]) {
    assert.deepEqual({ ...mod }, { x: 10, y: 20 });
  }
});

test("moving the try ahead of a snapshot would replace undefined with 10", async () => {
  const { entry, verdict } = runSpec("bindings_owners", { entry: "snapshot.mjs", config: "one.yaml", expected: 1 });
  assert.deepEqual({ ...(await import(entry)) }, { snapshot: undefined, x: 10, y: 20 });
  // Native dependency evaluation runs the guarded writes before the importer takes its snapshot.
  const advanced = await import("../../fixtures/cli/bindings_owners/advanced.mjs");
  assert.deepEqual({ ...advanced }, { snapshot: 10, x: 10, y: 20 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

for (const entry of ["pattern.mjs", "block.mjs"]) {
  test(`two owners cannot divide one source unit in ${entry}`, async () => {
    const result = runSpec("bindings_owners", { entry, expected: 1 });
    assert.deepEqual({ ...(await import(result.entry)) }, { x: 10, y: 20 });
    assert.match(result.verdict.reason, /source-unit ordinal .* has claims from left and right/);
  });
}

// Both var cells belong to the if statement. A pin on x moves y with it;
// a catchall receives only the separate, unclaimed declaration.
for (const [config, owner] of [
  ["one.yaml", "left"],
  ["catchall.yaml", "left"],
  ["statement.yaml", "statement"],
]) {
  test(`one owner receives both hoisted vars in ${config}`, async () => {
    const { importOutput, verdict } = runSpec("bindings_owners", { entry: "conditional.mjs", config });
    const moves = verdict.moves.map(({ owner, units }) => [owner, units]);
    assert.deepEqual(
      moves,
      config === "catchall.yaml"
        ? [
            [owner, [0]],
            ["rest", [1]],
          ]
        : [[owner, [0]]]
    );
    assert.deepEqual({ ...(await importOutput(`main/${owner}.mjs`)) }, { x: 10, y: 20 });
    if (config === "catchall.yaml") assert.deepEqual({ ...(await importOutput("main/rest.mjs")) }, { other: 30 });
    assert.deepEqual({ ...(await importOutput()) }, { x: 10, y: 20, other: 30 });
  });
}

for (const [config, otherOwner] of [
  ["config.yaml", "right"],
  ["conflict.yaml", "statement"],
]) {
  test(`the ${otherOwner} claim conflicts with the binding owner of the if statement`, () => {
    const { verdict } = runSpec("bindings_owners", { entry: "conditional.mjs", config, expected: 1 });
    const claims = verdict.reason.match(/source-unit ordinal 0 has claims from (\w+) and (\w+)/);
    assert.ok(claims, verdict.reason);
    assert.deepEqual(claims.slice(1).sort(), ["left", otherOwner]);
  });
}

test("guards settle through both a cross-module reference and a later alias in the same owner", async () => {
  const { importOutput } = runSpec("bindings_guards", { flags: ["--renames=on"] });
  const values = await importOutput("main/values.mjs");
  const aliases = await importOutput("main/aliases.mjs");
  const api = await importOutput();
  assert.equal(aliases.firstAlias, values.first);
  assert.equal(aliases.secondAlias, values.second);
  assert.equal(api.d, values.first);
  assert.equal(api.c, values.second);
  assert.equal(api.e, aliases.score);
  assert.equal(api.a, api.d);
  assert.equal(api.b, api.c);
  assert.deepEqual([aliases.firstAlias(), aliases.secondAlias(), api.e()], [1, 2, 12]);
});

for (const [reason, options] of [
  ["missing", { config: "missing.yaml" }],
  ["ambiguous", { entry: "ambiguous.mjs" }],
]) {
  test(`a ${reason} anchor blocks the dependent selector`, async () => {
    const { entry, verdict } = runSpec("bindings_guards", { ...options, expected: 1 });
    assert.equal((await import(entry)).e(), 12);
    assert.match(verdict.reason, /AST_CONTAINS_BINDING anchors .*firstAlias.*did not settle/);
  });
}

test("two owners import the same private helper while their local bindings stay separate", async () => {
  const { entry, importOutput } = runSpec("bindings_locals");
  const api = await importOutput();
  assert.deepEqual({ ...(await importOutput("main/inner.mjs")) }, { inner: api.inner });
  assert.deepEqual({ ...(await importOutput("main/outer.mjs")) }, { outer: api.outer });
  for (const mod of [await import(entry), api]) {
    assert.deepEqual(Object.keys(mod), ["inner", "outer", "set", "shadow", "t"]);
    assert.deepEqual([mod.t, mod.shadow()], ["outer", "inner"]);
    assert.deepEqual(mod.inner({ readable: "a" }), { readable: "aouter" });
    assert.equal(mod.outer({ readable: "b" }), "bouterouter");
  }
  api.set("!");
  assert.equal(api.t, "!");
  assert.equal(api.shadow(), "inner");
  assert.equal(api.outer({ readable: "b" }), "b!!");
});

test("two module functions with the same name fail before ownership selection", async () => {
  const { entry, verdict } = runSpec("bindings_locals", { entry: "duplicate.mjs", expected: 1 });
  await assert.rejects(import(entry), SyntaxError);
  assert.match(verdict.reason, /duplicate binding in JavaScript scope: inner/);
});

test("the calls select different helpers even though both arrows have the same body shape", async () => {
  const { importOutput, verdict } = runSpec("bindings_helpers", { flags: ["--renames=on"] });
  assert.deepEqual(Object.fromEntries(verdict.renames.map(({ binding, owner }) => [binding, owner])), {
    a: "beta",
    b: "beta",
    f: "beta",
    c: "alpha",
    d: "alpha",
    g: "alpha",
  });
  const api = await importOutput();
  assert.equal(api.g, (await importOutput("main/alpha.mjs")).alphaDecorator);
  assert.equal(api.f, (await importOutput("main/beta.mjs")).betaDecorator);
  assert.deepEqual([api.first, api.second], ["bA?", "aB!"]);
});

for (const file of ["direct.mjs", "guard.mjs", "entry.mjs"]) {
  for (const config of ["config.yaml", "together.yaml"]) {
    test(`read the initialized local Math in ${file} with ${config}`, async () => {
      const { entry, importOutput } = runSpec("bindings_hoist", { entry: file, config });
      const source = pathToFileURL(entry);
      source.searchParams.set("layout", config);
      const api = await importOutput();
      const readers = await importOutput("main/readers.mjs");
      assert.equal(readers.lazy, api.lazy);
      for (const mod of [await import(source), api]) {
        if (file === "guard.mjs") {
          const fallback = mod.init(() => {
            throw new Error();
          });
          assert.equal(fallback.PI, "fallback");
        }
        assert.equal(mod.eager, "primary-read");
        assert.equal(mod.lazy(), "primary");
        mod.replace("changed");
        assert.equal(mod.lazy(), "changed");
        assert.equal(mod.eager, "primary-read");
      }
      assert.equal(readers.lazy(), "changed");
      assert.equal(readers.eager, "primary-read");
    });
  }
}

test("leaving the private Math binding behind denies the readers their provider", () => {
  const { verdict } = runSpec("bindings_hoist", { config: "inline.yaml", expected: 1 });
  assert.equal(verdict.refusal.primaryCause, "unclaimed");
  assert.equal(verdict.refusal.blocker, "export-mismatch");
  assert.deepEqual(
    verdict.refusal.missingDependencies.map(({ readerModule, binding }) => [readerModule, binding]),
    [["main/readers.mjs", "Math"]]
  );
});

test("repeated var declarations in separate statements keep the last write to each cell", async () => {
  const { importOutput } = runSpec("bindings_hoist", { entry: "repeated.mjs", config: "together.yaml" });
  const api = await importOutput();
  assert.deepEqual([api.eager, api.lazy()], ["second", "second"]);
});

for (const [entry, marker] of [
  ["entry.mjs", "D"],
  ["class.mjs", "C"],
]) {
  test(`extract the prefix of ${entry} without moving an effect ahead of the default export`, async () => {
    const split = runSpec("bindings_default", { entry, config: "prefix.yaml", modules: ["start.yaml"] });
    const api = await split.importOutput();
    assert.equal(api.order, (await split.importOutput("main/start.mjs")).order);
    for (const mod of [await import(split.entry), api]) {
      assert.deepEqual(mod.order, ["S", marker, "Z"]);
      assert.equal(mod.after, 3);
      if (marker === "D") assert.equal(mod.default, 2);
      else assert.equal(mod.default.name, "Boot");
    }
    const { verdict } = runSpec("bindings_default", { entry, expected: 1 });
    assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 1 and 2/);
  });
}

test("extracting the readers alone would read Math.PI before the guarded initializer runs", () => {
  const { verdict } = runSpec("bindings_hoist", { entry: "guard.mjs", config: "inline.yaml", expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("private functions follow their reader while a shared provider stays with the catchall", async () => {
  const { ast, importOutput, verdict } = runSpec("bindings_private");
  const [decision] = verdict.layoutDecisions.chunks;
  assert.equal(decision.catchall, "rest");
  assert.deepEqual(decision.owners, ["rest", "api"]);
  assert.deepEqual(
    decision.privateHelpers.map(({ binding }) => binding),
    ["leaf", "wrap"]
  );
  assert.deepEqual(decision.residualUnits, verdict.moves.find(({ owner }) => owner === "rest").units);
  const declared = (file) =>
    ast(file)
      .body.filter((node) => node.type === "FunctionDeclaration")
      .map((node) => node.id.name);
  assert.deepEqual(declared("main/api.mjs"), ["leaf", "wrap", "run"]);
  assert.deepEqual(declared("main/rest.mjs"), ["shared", "exposed", "other"]);
  const api = await importOutput();
  assert.deepEqual(Object.keys(api), ["api", "other", "run"]);
  assert.equal(api.api(5), 7);
  assert.deepEqual(api.run(5), { result: 14 });
  assert.equal(api.other(5), 4);
});

test("private helper discovery requires the named selector", () => {
  const { verdict } = runSpec("bindings_private", { entry: "missing.mjs", expected: 1 });
  assert.equal(verdict.selectorFailure.outcomes[0].target_binding, "run");
  assert.equal(verdict.selectorFailure.outcomes[0].outcome.kind, "no_match");
});

test("a moved closure cannot import a private capture that stays in the entry", async () => {
  const { entry, verdict } = runSpec("bindings_capture", { expected: 1 });
  assert.equal((await import(entry)).result(5), 15);
  assert.equal(verdict.refusal.primaryCause, "unclaimed");
  assert.deepEqual(
    verdict.refusal.missingDependencies.map(({ readerModule, module, binding }) => [readerModule, module, binding]),
    [["main/multiply.mjs", "entry.mjs", "scale"]]
  );
});

for (const [entry, config, imports] of [
  ["public.mjs", "config.yaml", [["../public.mjs", ["scale"]]]],
  ["entry.mjs", "together.yaml", []],
]) {
  test(`the moved closure uses its capture from the requested owner in ${entry}`, async () => {
    const { entry: source, ast, importOutput } = runSpec("bindings_capture", { entry, config });
    const dependencies = ast("main/multiply.mjs").body.filter((s) => s.type === "ImportDeclaration");
    assert.deepEqual(
      dependencies.map((s) => [s.source.value, s.specifiers.map((spec) => spec.local.name)]),
      imports
    );
    for (const api of [await import(source), await importOutput()]) {
      assert.deepEqual([api.result.name, api.result(5)], ["mul", 15]);
    }
    assert.equal((await importOutput("main/multiply.mjs")).mul, (await importOutput()).result);
  });
}

test("a static relay keeps the class binding live while its first constructor stays fixed", async () => {
  function exercise(api) {
    const First = api.first;
    assert.equal(api.current, First);
    const initial = new First();
    for (let i = 0; i < 2; i++) {
      const previous = api.current;
      assert.equal(api.read(), previous);
      api.replace();
      assert.notEqual(api.current, previous);
      assert.equal(api.current, api.read());
      assert.equal(api.current, api.alias);
      assert.equal(api.first, First);
      assert.ok(initial instanceof First);
      assert.ok(!(initial instanceof api.current));
    }
  }
  const chunks = ["relay=relay.mjs", "provider=provider.mjs"];
  for (const placement of ["read", "both", "whole"]) {
    const { entry, importOutput } = runSpec("bindings_class_relay", { config: placement + ".yaml", chunks });
    if (placement === "read") exercise(await import(entry));
    exercise(await importOutput());
  }
  // Reassigning the class in a module that only imports it would throw.
  const { verdict } = runSpec("bindings_class_relay", { config: "write.yaml", chunks, expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
});

test("a write before const initialization cannot be moved onto an import", async () => {
  // SetMutableBinding checks initialization before immutability. Moving only
  // write would turn the direct TDZ binding into an initialized import and
  // change the caught ReferenceError to TypeError, even though the RHS ran.
  // Node 22 reports TypeError for both; it is not an oracle for this early write.
  const { entry } = runSpec("bindings_tdz_writer", { expected: 1 });
  const api = await import(entry);
  assert.equal(api.hits, 1);
  assert.throws(() => api.write(), TypeError);
  assert.equal(api.hits, 2);
  assert.equal(api.target, 1);
});

test("moving the startup caller would expose an uninitialized import to the writer's RHS", async () => {
  // In the source, rhs() returns 1 and the assignment throws TypeError. In
  // the proposed module, capture() runs while the entry is waiting for its
  // dependency: rhs() increments calls and then throws ReferenceError reading
  // target. The exported caught error distinguishes those two executions.
  const { entry } = runSpec("bindings_cycle_writer", { expected: 1 });
  const api = await import(entry);
  assert.ok(api.caught instanceof TypeError);
  assert.equal(api.calls, 1);
  assert.throws(() => api.write(), TypeError);
  assert.equal(api.calls, 2);
  assert.equal(api.target, 1);
});

const startupChunks = ["effect=effect.mjs", "provider=provider.mjs"];

test("a startup prefix crosses static imports without moving their edges", async () => {
  const { entry, ast, importOutput } = runSpec("bindings_prefix_import", { chunks: startupChunks });
  const requests = (file) => ast(file).body.filter((node) => node.type === "ImportDeclaration");
  assert.deepEqual(
    requests("entry.mjs").map((node) => node.source.value),
    ["./effect.mjs", "./provider.mjs", "./main/startup.mjs"]
  );
  assert.deepEqual(
    requests("main/startup.mjs").map((node) => node.source.value),
    ["../provider.mjs"]
  );
  // The side-effect import writes 1 before the moved calls append 2 and 3.
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(api.result, [12, 123, 123]);
  }
  const startup = await importOutput("main/startup.mjs");
  assert.deepEqual([startup.first, startup.second], [12, 123]);
});

test("a static import after the startup prefix still evaluates before its moved body", async () => {
  const { entry, ast, importOutput } = runSpec("bindings_prefix_import", {
    entry: "late-entry.mjs",
    config: "late.yaml",
    chunks: ["effect=late-before-effect.mjs", "provider=late-provider.mjs", "late-effect=late-effect.mjs"],
  });
  const requests = (file) => ast(file).body.filter((node) => node.type === "ImportDeclaration");
  assert.deepEqual(
    requests("late-entry.mjs").map((node) => node.source.value),
    ["./late-before-effect.mjs", "./late-provider.mjs", "./late-effect.mjs", "./main/startup.mjs"]
  );
  for (const api of [await import(entry), await importOutput()]) {
    // Both side-effect imports evaluate before either moved statement: 1, 4, 2, 3.
    assert.deepEqual(api.result, [142, 1423, 1423]);
  }
});

for (const [config, reason] of [
  ["missing.yaml", /startup\.mjs: imports: missing provider\.mjs/],
  ["no-effect.yaml", /missing effect\.mjs .*side-effect import/],
  ["reordered.yaml", /different machine thresholds or states after completed statements/],
]) {
  test(`a startup prefix still checks imported reads and side effects with ${config}`, () => {
    const { verdict } = runSpec("bindings_prefix_import", { chunks: startupChunks, config, expected: 1 });
    assert.match(verdict.reason, reason);
  });
}

test("a startup prefix reads the catchall's private cell before and after initialization", async () => {
  const { entry, importOutput } = runSpec("bindings_prefix_rest");
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(Object.keys(api), ["early", "read"]);
    assert.equal(api.early, undefined);
    assert.equal(api.read(), 5);
  }
  const startup = await importOutput("main/startup.mjs");
  assert.equal(startup.read, (await importOutput()).read);
  assert.equal((await importOutput("main/rest.mjs")).late, 5);
});

test("a startup prefix moves the exported declaration and leaves its alias on the entry", async () => {
  const { entry, importOutput } = runSpec("bindings_prefix_rest", { entry: "metadata.mjs" });
  const output = await importOutput();
  for (const api of [await import(entry), output]) {
    assert.deepEqual(Object.keys(api), ["capture", "early", "read"]);
    assert.equal(api.capture, api.read);
    assert.equal(api.early, undefined);
    assert.equal(api.capture(), 5);
  }
  const startup = await importOutput("main/startup.mjs");
  assert.equal(startup.read, output.read);
  assert.equal(Object.hasOwn(startup, "capture"), false);
});

test("reversing the requests would initialize the captured var before the early read", () => {
  const { verdict } = runSpec("bindings_prefix_rest", { config: "reversed.yaml", expected: 1 });
  assert.equal(verdict.refusal.blocker, "schedule-proof");
});

test("leaving the private cell in the entry would add a public export", () => {
  const { verdict } = runSpec("bindings_prefix_rest", { config: "inline.yaml", expected: 1 });
  assert.equal(verdict.refusal.blocker, "export-mismatch");
  assert.equal(verdict.refusal.primaryCause, "unclaimed");
  assert.deepEqual(
    verdict.refusal.missingDependencies.map(({ binding }) => binding),
    ["late"]
  );
});

for (const entry of ["entry.mjs", "spread.mjs"]) {
  test(`a copy can cross a call that reads its source after another effect in ${entry}`, async () => {
    const split = runSpec("bindings_shared_read", { entry, ecmascript: true, preview: { level: "up-to-stop" } });
    const { source } = await split.importOutput("main/pair.mjs");
    const api = await split.importOutput();
    assert.equal(api.copy, source);
    assert.deepEqual(api.kept, [1, source]);
    assert.equal(api.calls, 1);
  });
}

test("a copy cannot cross a call whose earlier argument replaces its source", async () => {
  const { entry, verdict } = runSpec("bindings_shared_read", {
    entry: "writer.mjs",
    config: "writer.yaml",
    expected: 1,
  });
  assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_moved_region_access");
  const api = await import(entry);
  assert.equal(api.copy.value, 2);
});
