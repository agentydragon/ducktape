import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures", "lazy_cycles");

function cycleOptions(entryImports = ["b", "log", "a", "result"], includeBackEdge = true) {
  const source = readFileSync(path.join(fixtures, "two_module/entry.mjs"), "utf8");
  const owners = [
    { name: "log", bindings: ["log"] },
    {
      name: "a",
      bindings: ["isA"],
      sourceMatches: [{ match: 'log.push("a ready");', claimStatement: true }],
      imports: [...(includeBackEdge ? ["b"] : []), "log"],
    },
    {
      name: "b",
      bindings: ["isB"],
      sourceMatches: [{ match: 'log.push("b ready");', claimStatement: true }],
      imports: ["a", "log"],
    },
    { name: "result", bindings: ["result"], imports: ["a", "b"] },
  ];
  return { source, owners, entryImports, importOrder: ["log", "b", "a", "result"] };
}

test("a lazy two-module cycle runs in source order", () => {
  const { entry, out, verdict } = runSelectorSpec(cycleOptions());
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  assert.deepEqual(observeModule(entry).exports.log, ["a ready", "b ready"]);
});

test("entering the cycle through the other owner refuses to reverse startup effects", () => {
  const { out, verdict } = runSelectorSpec({
    ...cycleOptions(["a", "b", "log", "result"]),
    expectedExit: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});

test("a consumer can enter the cycle before the facade's direct requests", () => {
  const viaResult = (imports) => {
    const spec = cycleOptions(["log", "result", "b", "a"]);
    spec.owners.find(({ name }) => name === "b").imports = ["log", "a"];
    spec.owners.find(({ name }) => name === "result").imports = imports;
    return spec;
  };
  const { out } = runSelectorSpec(viaResult(["b", "a"]));
  const { log, result } = observeModule(path.join(out, "entry.mjs")).exports;
  assert.deepEqual(log, ["a ready", "b ready"]);
  assert.equal(result, true);
  const reversed = runSelectorSpec({ ...viaResult(["a", "b"]), expectedExit: 1 });
  assert.equal(existsSync(reversed.out), false);
  const { scheduleFailure } = reversed.verdict.refusal;
  // Locate both effects in the source and in the candidate's reversed schedule.
  const { candidateOrder, original, candidate, units } = scheduleFailure;
  const source = readFileSync(path.join(fixtures, "two_module", "entry.mjs"), "utf8");
  assert.deepEqual(
    units
      .filter(({ id }) => id === original.unit || id === candidate.unit)
      .map((unit) => [source.slice(...unit.source.range), unit.candidate.module, unit.candidate.position]),
    [
      ['log.push("a ready");', "main/a.mjs", 4],
      ['log.push("b ready");', "main/b.mjs", 2],
    ]
  );
  // log.mjs already finished. Neither that sibling nor the facade's later
  // direct requests belong to the first-visit path through result.mjs.
  assert.deepEqual(
    candidateOrder.map(({ module, position, firstImporter }) => [module, position, firstImporter]),
    [
      ["main/b.mjs", 1, "main/a.mjs"],
      ["main/a.mjs", 2, "main/result.mjs"],
      ["main/result.mjs", 3, "entry.mjs"],
      ["entry.mjs", 4, null],
    ]
  );
  assert.deepEqual(candidateOrder[0].requests, [{ index: 1, module: "main/a.mjs" }]);
  assert.deepEqual(candidateOrder[2].requests, [
    { index: 0, module: "main/a.mjs" },
    { index: 1, module: "main/b.mjs" },
  ]);
  assert.deepEqual(
    candidateOrder[3].requests.map(({ index }) => index),
    [1, 2, 3]
  );
});

test("a selector owner cannot omit a dependency", () => {
  const { out, verdict } = runSelectorSpec({ ...cycleOptions(undefined, false), expectedExit: 1 });
  assert.match(verdict.reason, /main\/a\.mjs: imports: missing main\/b\.mjs/);
  assert.equal(existsSync(out), false);
});

test("an eager cycle is refused even when the owners import each other", () => {
  const source = readFileSync(path.join(fixtures, "eager/entry.mjs"), "utf8");
  const { out, verdict } = runSelectorSpec({
    source,
    owners: [
      { name: "a", bindings: ["A", "A2"], imports: ["b"] },
      { name: "b", bindings: ["B"], imports: ["a"] },
    ],
    expectedExit: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});

test("a top-level call into the lazy cycle keeps its source order", () => {
  const source = readFileSync(path.join(fixtures, "init_call/entry.mjs"), "utf8");
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [
      { name: "a", bindings: ["isA", "seen"], imports: ["b"] },
      { name: "b", bindings: ["isB"], imports: ["a"] },
    ],
    entryImports: ["a", "b"],
  });
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

test("a top-level call before its callee's initialization is refused", () => {
  const source = readFileSync(path.join(fixtures, "init_call/entry.mjs"), "utf8");
  const { out, verdict } = runSelectorSpec({
    source,
    owners: [
      { name: "a", bindings: ["isA", "seen"], imports: ["b"] },
      { name: "b", bindings: ["isB"], imports: ["a"] },
    ],
    entryImports: ["b", "a"],
    expectedExit: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});

test("the import-depth limit checks the authored selector graph", () => {
  const enough = runSelectorSpec({ ...cycleOptions(), flags: ["--max-import-depth", "4"] });
  assert.equal(enough.verdict.guarantee, "all_outcomes");
  const deep = runSelectorSpec({ ...cycleOptions(), flags: ["--max-import-depth", "2"], expectedExit: 1 });
  assert.match(deep.verdict.reason, /output import depth/);
  assert.equal(existsSync(deep.out), false);
});
