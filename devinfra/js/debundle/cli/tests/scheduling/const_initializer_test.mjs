import assert from "node:assert/strict";
import { copyFileSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "const_initializer");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function move(source, name, bindings, { expectedExit = 0, mode = "certified_startup" } = {}) {
  return runSelectorSpec({
    source,
    owners: [{ name, bindings }],
    host: mode === "placement_only" ? { builtins: ["ecmascript"] } : undefined,
    expectedExit,
    mode,
  });
}

test("the fixture reads `late` in its TDZ", () => {
  assert.deepEqual(original, { output: "1 ReferenceError 2 2\nmade ReferenceError 2\n", exports: {} });
});

test("a const call initializer moves with its callee and keeps the program's output", () => {
  const { verdict, out } = move(readFileSync(entry, "utf8"), "made", ["box", "made", "make"], {
    mode: "placement_only",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/made.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("a const initialized ahead of a read in its TDZ is refused", () => {
  const { verdict } = move(readFileSync(entry, "utf8"), "late", ["late"], { expectedExit: 1 });
  assert.equal(verdict.status, "rejected");
});

test("a const whose binding a function in another module assigns is refused", () => {
  const source = [
    "const fixed = make();",
    "function make() { return {}; }",
    "function reassign() { try { fixed = 1; return 'assigned'; } catch (e) { return e.name; } }",
    "export const attempt = reassign();",
  ].join("\n");
  const { verdict } = move(source, "fixed", ["fixed", "make"], { expectedExit: 1 });
  assert.match(verdict.reason, /assignment to imported binding fixed/);
});

test("a const member read of a record moves ahead of a unit it followed", () => {
  const memberFixture = path.join(import.meta.dirname, "../../fixtures", "const_member_read");
  const memberEntry = path.join(memberFixture, "entry.mjs");
  const before = observeModule(path.join(memberFixture, "consumer.mjs"));
  const { verdict, out } = move(readFileSync(memberEntry, "utf8"), "font", ["FONT", "DEFAULT"], {
    mode: "placement_only",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/font.mjs"]);
  copyFileSync(path.join(memberFixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), before);
});
