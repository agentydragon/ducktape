// `const x = <call | member | chain>` lowers concretely, like a `var`, and keeps
// `const` semantics: a read in its TDZ throws and an assignment to it throws.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixedLeaf = { target: "fixed.mjs", importOrder: [], imports: { "entry.mjs": ["fixed.mjs"] } };
const fontLeaf = { target: "font.mjs", importOrder: [], imports: { "entry.mjs": ["font.mjs"] } };
const lateLeaf = { target: "late.mjs", importOrder: [], imports: { "entry.mjs": ["late.mjs"] } };
const madeLeaf = { target: "made.mjs", importOrder: [], imports: { "entry.mjs": ["made.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "const_initializer");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function move(units, layout, expectedExit, input = entry) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "const-initializer-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", input, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

test("the fixture reads `late` in its TDZ", () => {
  assert.deepEqual(original, { output: "1 ReferenceError 2 2\nmade ReferenceError 2\n", exports: {} });
});

test("a const call initializer moves with its callee and keeps the program's output", () => {
  const { verdict, out } = move([0, 1, 2], madeLeaf, 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "made.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("a const initialized ahead of a read in its TDZ is refused", () => {
  const { verdict, out } = move([5], lateLeaf, 1);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a const whose binding a function in another module assigns is refused", () => {
  // Kept out of the linted fixtures: the assignment throws a TypeError at run time.
  const source = [
    "const fixed = make();",
    "function make() { return {}; }",
    "function reassign() { try { fixed = 1; return 'assigned'; } catch (e) { return e.name; } }",
    "export const attempt = reassign();",
  ].join("\n");
  const input = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "const-assign-")), "entry.mjs");
  writeFileSync(input, source);
  const { verdict } = move([0, 1], fixedLeaf, 1, input);
  assert.match(verdict.reason, /assignment to imported binding fixed/);
});

test("a const member read of a record moves ahead of a unit it followed", () => {
  // `PrefixProjection` proves `FONT.code` in both orders; an opaque unit has no such proof.
  const memberFixture = path.join(import.meta.dirname, "../../fixtures", "const_member_read");
  const before = observeModule(path.join(memberFixture, "consumer.mjs"));
  const { verdict, out } = move([0, 2], fontLeaf, 0, path.join(memberFixture, "entry.mjs"));
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "font.mjs"]);
  copyFileSync(path.join(memberFixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), before);
});
