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
