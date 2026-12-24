import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { runSpec } from "../../cli_fixture.mjs";

test("the public parser captures the installed function from a shared registry", async () => {
  const { entry, importOutput } = runSpec("initialization_registry", { ecmascript: true, flags: ["--renames=off"] });
  for (const api of [await import(entry), await importOutput()]) {
    assert.equal(api.parse, api.installed);
    assert.equal(api.parse("blue"), "color:blue");
  }
});

test("reading the parser before installation would export undefined", () => {
  const { verdict } = runSpec("initialization_registry", {
    config: "early.yaml",
    ecmascript: true,
    flags: ["--renames=off"],
    expected: 1,
  });
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
});

for (const config of ["config.yaml", "local.yaml"]) {
  test("nested reader tracks the setter's live cell: " + config, async () => {
    const { importOutput } = runSpec("initialization_closure", { config });
    const api = await importOutput();
    const cell = await importOutput("main/cell.mjs");
    assert.equal(api.handle(), "initial");
    api.setState("updated");
    assert.equal(api.handle(), "updated");
    assert.equal(cell.state, "updated");
    assert.equal(api.state, "updated");
    assert.equal("install" in cell, false);
    if (config === "config.yaml") {
      const listener = await importOutput("main/listener.mjs");
      assert.deepEqual(Object.keys(listener), ["install"]);
    } else {
      assert.equal(cell.handle, api.handle);
    }
  });
}

test("the nested writer must stay with the cell it rebinds", async () => {
  const entry = "write.mjs";
  const { importOutput } = runSpec("initialization_closure", { entry, config: "local.yaml" });
  const api = await importOutput();
  assert.equal(api.state, "initial");
  api.handle();
  assert.equal(api.state, "updated");

  const { verdict } = runSpec("initialization_closure", { entry, expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding state/);
});

test("extracting the logger without Backend would run new Backend() in its TDZ", async () => {
  const { importOutput } = runSpec("initialization_logger");
  const api = await importOutput();
  assert.ok(api.currentLogger instanceof api.Backend);
  assert.equal(api.currentLogger.tag, "B");

  const { verdict } = runSpec("initialization_logger", { config: "cycle.yaml", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
});

const freeze = ["--host-promise", "native-object-freeze"];

test("freezing a record stores its callback without reading later", async () => {
  const { importOutput } = runSpec("initialization_early", { ecmascript: true, flags: freeze });
  const { early } = await importOutput();
  assert.ok(Object.isFrozen(early));
  assert.equal(early.name, "first");
  assert.equal(early.callback(), "later");

  // TODO: certify lift.yaml for this entry too. prepare stores the callback
  // without invoking it; freezing the plain record does not read later.
});

test("lifting a binding captured by a stored callback preserves the later read", async () => {
  const { entry, importOutput } = runSpec("initialization_early", { entry: "record.mjs", config: "lift.yaml" });
  assert.equal((await importOutput("main/values.mjs")).later, "later");
  for (const api of [await import(entry), await importOutput()]) {
    assert.equal(api.early.callback(), "later");
  }
});

test("lifting later preserves a callback returned through a parameter", async () => {
  const { entry, importOutput } = runSpec("initialization_early", { entry: "forward.mjs", config: "lift.yaml" });
  assert.equal((await importOutput("main/values.mjs")).later, "later");
  for (const api of [await import(entry), await importOutput()]) {
    assert.equal(api.early(), "later");
  }
});

test("lifting later would remove the TDZ error when the helper invokes the callback", async () => {
  const { entry, verdict } = runSpec("initialization_early", { entry: "invoke.mjs", config: "lift.yaml", expected: 1 });
  await assert.rejects(import(entry), ReferenceError);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange/);
});

for (const [entry, flags, value] of [
  ["argument.mjs", freeze, undefined],
  ["nested.mjs", [], 0],
  ["array.mjs", [], 0],
]) {
  test("lifting later changes an eager read in " + entry, async () => {
    const { importOutput } = runSpec("initialization_early", { ecmascript: true, entry, flags });
    const { early, later } = await importOutput();
    if (entry === "argument.mjs") {
      assert.ok(Object.isFrozen(early));
      assert.deepEqual(early, { value });
      assert.equal(later, "later");
    } else {
      assert.equal(early, value);
      assert.equal(later, 42);
    }
    const { verdict } = runSpec("initialization_early", {
      ecmascript: true,
      entry,
      flags,
      config: "lift.yaml",
      expected: 1,
    });
    assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange/);
  });
}

test("freezing a Proxy needs the ownKeys effect before later initializes", () => {
  // TODO: prove SetIntegrityLevel dispatches ownKeys: certify early === undefined
  // and later === "later" in source order; still refuse lift.yaml (early would change).
  for (const config of ["config.yaml", "lift.yaml"]) {
    const { verdict } = runSpec("initialization_early", {
      ecmascript: true,
      entry: "proxy.mjs",
      config,
      flags: freeze,
      expected: 1,
    });
    if (config === "lift.yaml") assert.match(verdict.reason, /cannot exchange/);
    else assert.match(verdict.reference.reason, /Proxy internal method/);
  }
});

test("Set construction from array spread retains insertion order and deduplicates across the spread boundary", async () => {
  const { importOutput } = runSpec("initialization_sets", { ecmascript: true });
  const { trace, seed, sibling, copied } = await importOutput();
  assert.deepEqual(trace, ["before", "after"]);
  assert.deepEqual(seed, ["a", "a", "b"]);
  assert.deepEqual([...sibling], ["x"]);
  assert.deepEqual([...copied], ["a", "b", "c"]);
});

// TODO: move seed, sibling and copied, proving Set iterator acquisition
// and stepping. The throwing cases also need IteratorClose on abrupt exit.
for (const [entry, reason, events] of [
  ["spread.mjs", /Set[.]prototype[.]values/, ["before", "after"]],
  ["tail.mjs", /Set[.]prototype[.]values/, ["before", "tail", "stop", "after"]],
  ["adder.mjs", /intrinsic Set[.]prototype[.]add/, ["before", "first", "stop", "after"]],
]) {
  test(`Set initialization in ${entry} stops at the unproved intrinsic`, async () => {
    const { verdict, entry: source } = runSpec("initialization_sets", { ecmascript: true, entry, expected: 1 });
    assert.match(verdict.reference.reason, reason);
    const api = await import(source);
    assert.deepEqual(api.trace, events);
    if (entry === "spread.mjs") {
      assert.deepEqual([...api.seed], ["a", "b"]);
      assert.deepEqual([...api.sibling], ["x"]);
      assert.deepEqual([...api.copied], ["a", "b", "c"]);
    }
  });
}

test("a repeated var replaces data with an accessor only after the first read", async () => {
  const { importOutput } = runSpec("initialization_accessor", { ecmascript: true });
  const { before, after, calls } = await importOutput();
  assert.deepEqual([before, after, calls], ["before", "after", 1]);

  const { verdict } = runSpec("initialization_accessor", { ecmascript: true, config: "lift.yaml", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
});

test("both factories escape the same computed-key record and arrays", async () => {
  const { importOutput } = runSpec("initialization_records");
  const { first, second, makeSecond } = await importOutput();
  assert.deepEqual(first, { first: [11], last: [29] });
  assert.equal(first, second);
  assert.equal(first, makeSecond());
  first.last.push(31);
  assert.deepEqual(second.last, [29, 31]);
});

const collections = {
  config: "collections.yaml",
  modules: ["collections.yaml", "all.yaml"],
};

test("reads of three empty collections cross the prologue under a second host promise", async () => {
  const { importOutput } = runSpec("initialization_collections", {
    ...collections,
    ecmascript: true,
    flags: ["--host-promise", "typeof-require-undefined"],
    preview: { level: "up-to-stop", reason: "unsupported host reference globalThis" },
  });
  const { first, second, third, all } = await importOutput();
  assert.ok(first instanceof WeakMap);
  assert.deepEqual([[...second], [...third]], [[], []]);
  assert.ok(all.length === 3 && [first, second, third].every((value, i) => all[i] === value));
});

test("a collection built from an array stays before the prologue", () => {
  // The constructor reads its adder from the prototype. The page can put a
  // getter there, and no promise says that it did not.
  const { entry, verdict } = runSpec("initialization_collections", {
    ...collections,
    entry: "arrays.mjs",
    ecmascript: true,
    flags: ["--host-promise", "typeof-require-undefined"],
    expected: 1,
  });
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  const rows = readFileSync(entry, "utf8").split("\n");
  const prologue = rows.findIndex((row) => row.startsWith("!("));
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "adder-"));
  const moved = path.join(tmp, "moved.mjs");
  writeFileSync(moved, [...rows.splice(prologue, 3), ...rows].join("\n"));
  const preload = path.join(tmp, "getter.mjs");
  const getter = "get() { if (globalThis.prologue) throw new RangeError(); return add; }";
  writeFileSync(preload, `const { add } = Set.prototype; Object.defineProperty(Set.prototype, "add", { ${getter} });`);
  assert.equal(observeModule(entry, preload).error, undefined);
  assert.equal(observeModule(moved, preload).error, "RangeError");
});

test("the reads stay when no promise covers the collection bindings", () => {
  const { verdict } = runSpec("initialization_collections", { ...collections, expected: 1 });
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
});

for (const [entry, reads] of [
  ["shadowed.mjs", ({ first }) => first.seen],
  ["adder.mjs", ({ seen }) => seen],
]) {
  test("an empty collection in " + entry + " reads the later record", async () => {
    const { entry: source, verdict } = runSpec("initialization_collections", {
      ecmascript: true,
      entry,
      modules: ["record.yaml"],
      expected: 1,
    });
    assert.equal(reads(await import(source)), undefined);
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  });
}
