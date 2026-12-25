import assert from "node:assert/strict";
import { cpSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

// TODO: prove asynchronous module scheduling (including async disposal) so
// these splits certify and the emitted modules finish linking and evaluating.
for (const entry of ["object_key.mjs", "class_key.mjs", "loop.mjs", "dispose.mjs"]) {
  test(`module evaluation can suspend in ${entry}`, () => {
    const { verdict } = runSpec("realizability_await", { entry, expected: 1 });
    assert.match(verdict.reason, /top-level `await`/);
  });
}

test("await inside an async method or function does not suspend the module", async () => {
  const method = runSpec("realizability_await");
  const { Worker } = await method.importOutput();
  assert.equal(await new Worker().run(), 42);

  const fn = runSpec("realizability_await", { entry: "function.mjs", ecmascript: true });
  assert.equal(await (await fn.importOutput()).result, 42);
});

test("a packed declaration has independent dependencies for each owner", async () => {
  const { importOutput } = runSpec("realizability_declarators");
  const { first, second, result } = await importOutput();
  assert.deepEqual([first, second, result], [2, 42, 1]);
});

test("a record can read initialized bindings across an independent declaration", async () => {
  const split = runSpec("realizability_declarators", { entry: "record.mjs", config: "record.yaml" });
  for (const { result, second, other } of [await import(split.entry), await split.importOutput()]) {
    assert.deepEqual(result, { base: 1, first: "x" });
    assert.equal(second, result);
    assert.equal(other, 42);
  }
});

test("a record cannot read a binding from the owner that needs the record", async () => {
  const split = runSpec("realizability_declarators", { entry: "record_cycle.mjs", config: "cycle.yaml", expected: 1 });
  assert.ok(split.verdict.refusal.scheduleFailure, split.verdict.reason);
  const { result, second } = await import(split.entry);
  assert.equal(result.other, 42);
  assert.equal(second, result);
});

for (const entry of ["cycle.mjs", "wrapped.mjs"]) {
  test(`neither owner can run first without an early lexical read in ${entry}`, async () => {
    const attempt = runSpec("realizability_declarators", { entry, config: "cycle.yaml", expected: 1 });
    assert.ok(attempt.verdict.refusal.scheduleFailure, attempt.verdict.reason);
    const { result } = await import(attempt.entry);
    assert.deepEqual(result, entry === "cycle.mjs" ? 1 : { value: 42 });
  });
}

test("an array reading the record owner cannot move ahead of the record's input", async () => {
  const split = runSpec("realizability_declarators", { entry: "array_cycle.mjs", config: "cycle.yaml", expected: 1 });
  assert.ok(split.verdict.refusal.scheduleFailure, split.verdict.reason);
  const { result, second } = await import(split.entry);
  assert.deepEqual(result, { base: 1, first: "x", other: 42 });
  assert.deepEqual(second, ["x"]);
});

test("independent record and array allocations preserve the public values in either layout", async () => {
  const split = runSpec("realizability_declarators", { entry: "pure.mjs" });
  const ordered = runSpec("realizability_declarators", { entry: "pure.mjs", config: "source_order.yaml" });
  for (const { result, second } of [
    await import(split.entry),
    await split.importOutput(),
    await ordered.importOutput(),
  ]) {
    assert.deepEqual(result, { base: 1, first: "x" });
    assert.deepEqual(second, [42]);
  }
});

test("an explicit catchall keeps effects on both sides of the selected initializer", async () => {
  const { importOutput, verdict } = runSpec("realizability_catchall");
  assert.deepEqual(
    verdict.moves.map((move) => move.owner),
    ["body"]
  );
  const { trace, snapshot } = await importOutput();
  assert.equal(snapshot, "before:middle");
  assert.equal(trace, "before:middle:after");
});

test("named catchall runs keep unclaimed effects between authored modules", async () => {
  const { importOutput, verdict } = runSpec("realizability_runs");
  assert.deepEqual(
    verdict.moves.map(({ owner, units }) => [owner, units]),
    [
      ["residual/setup", [0]],
      ["view/first", [1]],
      ["residual/middle", [2]],
      ["view/second", [3]],
      ["residual/rest", [4]],
    ]
  );
  const { trace, first, second } = await importOutput();
  assert.deepEqual([first, second, trace.text], ["before", "before:middle", "before:middle:after"]);
});

test("catchall runs must follow the source order of the owners they stop at", () => {
  const { verdict } = runSpec("realizability_runs", { config: "reversed.yaml", expected: 1 });
  assert.match(verdict.reason, /residual\/middle: view\/first starts at unit 1/);
});

test("the catchall owns the job that rebinds its live export", async () => {
  const { importOutput } = runSpec("realizability_catchall", { entry: "rebind.mjs", ecmascript: true });
  const { initial, snapshot } = await importOutput();
  assert.equal(initial, null);
  assert.equal(snapshot, true);
});

test("an explicit statement stays out of the catchall beside an unrelated provider", async () => {
  const { ast, importOutput } = runSpec("realizability_claims");
  for (const [owner, calls] of [
    ["start", ["before"]],
    ["body", ["after"]],
    ["extra", []],
  ]) {
    const statements = ast(`main/${owner}.mjs`).body.filter((s) => s.type === "ExpressionStatement");
    assert.deepEqual(
      statements.map((s) => s.expression.arguments[0].value),
      calls
    );
  }
  const { snapshot, trace, provider } = await importOutput();
  assert.deepEqual([snapshot, trace, provider()], ["before", "beforeafter", 42]);
});

test("a retained lazy back reference cannot make an early read of the entry safe", async () => {
  const refused = runSpec("realizability_retained", { expected: 1 });
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);
  const { importOutput } = runSpec("realizability_retained", { config: "provider.yaml" });
  assert.equal((await importOutput()).lazy(), "alpha-beta");
});

test("a startup read can cross owners directly or through two residual calls", async () => {
  const direct = runSpec("realizability_init");
  assert.equal((await direct.importOutput()).initial, "ready");
  const chain = runSpec("realizability_init", { entry: "chain.mjs", config: "chain.yaml" });
  assert.equal((await chain.importOutput()).initial, "ready");
});

test("a public mediator observes the initialized value from a cycle of private owners", async () => {
  // Entering through helpers would evaluate state before its seed.
  const entry = "mediated.mjs";
  const refused = runSpec("realizability_init", { entry, config: "helpers_first.yaml", expected: 1 });
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);
  const ordered = runSpec("realizability_init", { entry, config: "mediated.yaml" });
  const { entry: source, importOutput } = ordered;
  for (const api of [await import(source), await importOutput()]) {
    assert.deepEqual({ ...api }, { initial: "alpha-via-alpha-beta" });
  }
});

test("an import edge overrides priority until the ownership removes the inversion", async () => {
  const safe = runSpec("realizability_registration_order");
  const original = await import(safe.entry);
  const split = await safe.importOutput();
  const observe = ({ state, later, readLater }) => ({
    value: state.value,
    later,
    readLater: readLater(),
  });
  assert.deepEqual(observe(split), observe(original));
  assert.deepEqual(observe(split), { value: 12, later: "available", readLater: "available" });
  const firstModule = readFileSync(path.join(safe.out, "main/first.mjs"), "utf8");
  assert.doesNotMatch(firstModule, /second\.mjs/);

  // With the same import priority, putting readLater beside the first write
  // makes first import second. ESM evaluates that dependency first, reversing
  // the writes; the strict schedule proof must refuse publication.
  const refused = runSpec("realizability_registration_order", {
    config: "dependency_reverses_order.yaml",
    expected: 1,
  });
  assert.ok(refused.verdict.refusal.scheduleFailure, refused.verdict.reason);
});

test("explicit entry imports cannot reverse registration writes", () => {
  // Keep the safe ownership and priority. Pinning the entry imports to
  // second, first would change the public value from 12 to 21.
  const { verdict } = runSpec("realizability_registration_order", {
    config: "reversed_imports.yaml",
    expected: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("the checked and emitted entry requests preserve registration order", async () => {
  const fixture = "realizability_registration_order";
  const options = { ecmascript: true, flags: ["--renames=off"] };
  const ordered = runSpec(fixture, { ...options, config: "ordered_imports.yaml" });
  const forward = ["main/state.mjs", "main/first.mjs", "main/second.mjs"];
  assert.deepEqual(ordered.verdict.checks[0].request.imports["entry.mjs"], forward);

  const { body, sourceText } = ordered.ast("entry.mjs");
  const requests = body.filter((stmt) => stmt.source);
  assert.deepEqual(
    requests.map((stmt) => stmt.source.value),
    forward.map((name) => "./" + name)
  );
  assert.equal((await import(ordered.entry)).state.value, 12);
  assert.equal((await ordered.importOutput()).state.value, 12);

  const reversed = runSpec(fixture, { ...options, config: "reversed_imports.yaml", expected: 1 });
  assert.deepEqual(reversed.verdict.batchCheck.request.imports["entry.mjs"], [
    "main/state.mjs",
    "main/second.mjs",
    "main/first.mjs",
  ]);
  assert.ok(reversed.verdict.refusal.scheduleFailure, reversed.verdict.reason);

  // Refusal leaves no output. Swap just the two requests in a copy of the
  // accepted tree so Node evaluates both writes again in a fresh module graph.
  const replay = ordered.out + "-reversed";
  cpSync(ordered.out, replay, { recursive: true });
  const [, first, second] = requests;
  const entry = path.join(replay, "entry.mjs");
  writeFileSync(
    entry,
    sourceText.slice(0, first.start) +
      sourceText.slice(second.start, second.end) +
      sourceText.slice(first.end, second.start) +
      sourceText.slice(first.start, first.end) +
      sourceText.slice(second.end)
  );
  assert.equal((await import(entry)).state.value, 21);
});

test("starting the state owner first cannot repair an original TDZ throw", async () => {
  const { entry, verdict } = runSpec("realizability_init", { entry: "early.mjs", ecmascript: true, expected: 1 });
  await assert.rejects(import(entry), ReferenceError);
  assert.ok(verdict.refusal.scheduleFailure);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);

  // Keeping the read before the initializer reaches the source's TDZ at startup.
  const originalOrder = runSpec("realizability_init", {
    entry: "early.mjs",
    config: "source_order.yaml",
    ecmascript: true,
    expected: 1,
  });
  assert.equal(originalOrder.verdict.reference.end, "stopped");
  assert.match(originalOrder.verdict.reference.reason, /cannot access .*state.* before initialization/);
});

test("a hoisted factory can close the import cycle without reading the list early", async () => {
  const { importOutput } = runSpec("realizability_factory");
  const { list, readList } = await importOutput();
  assert.deepEqual(list, [1]);
  assert.equal(readList(), list);
});

test("entering a cycle through an early reader keeps the initializer after state", async () => {
  const { importOutput } = runSpec("realizability_cycle");
  const { initial, early, readMiddle } = await importOutput();
  assert.deepEqual([initial, early(), readMiddle()], ["ready", "ready", "ready-mid"]);
});

test("heritage invokes its callback eagerly while a back reference stays lazy", async () => {
  const { importOutput } = runSpec("realizability_heritage", { ecmascript: true });
  const { api, Derived, back } = await importOutput();
  assert.equal(api.seen, 1);
  assert.equal(back(), Derived);
});

test("pruning a named import from the entry retains its module's load order", async () => {
  const { importOutput } = runSpec("realizability_load", { chunks: ["source=source.mjs", "events=events.mjs"] });
  const { first, second } = await importOutput();
  assert.deepEqual([first, second], ["source:first", "source:first:second"]);
});
