import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

function split(source, units) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "complete-prefix-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const child = spawnSync(process.env.OPERATIONS, [entry, log, out], { encoding: "utf8" });
  assert.ifError(child.error);
  return { entry, out, status: child.status, verdict: JSON.parse(child.stdout) };
}

const refusal = /publication requires ordered links or an all-outcomes proof of the final layout/;

for (const [name, source, units] of [
  [
    "a constant ahead of a class, before a host call",
    'class Base { name() { return "base"; } } const separator = " "; console.log(new Base().name() + separator);',
    [1],
  ],
  ["an object ahead of two classes", "class A {} class B {} const c = { k: 1 }; export { A, B, c };", [2]],
]) {
  test(`closed initializers that all complete exchange with equal runs: ${name}`, () => {
    const { entry, out, status, verdict } = split(source, units);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.agreement, "equal-runs");
    const before = observeModule(entry);
    assert.deepEqual(Object.keys(observeModule(path.join(out, "entry.mjs")).exports), Object.keys(before.exports));
    assert.equal(observeModule(path.join(out, "entry.mjs")).output, before.output);
  });
}

for (const [name, source, units] of [
  // The world decides how the call ends, so the prefix need not complete.
  ["a host call", 'console.log("first"); class A {} const c = 1; export { A, c };', [2]],
  // `Derived` reads `Base`: it is not a closed initializer.
  [
    "a declaration that reads an earlier one",
    "class Base {} class Derived extends Base {} const c = 1; export { Derived, c };",
    [2],
  ],
]) {
  test(`an exchange whose prefix contains ${name} is refused`, () => {
    const { out, status, verdict } = split(source, units);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, refusal);
    assert.equal(existsSync(out), false);
  });
}
