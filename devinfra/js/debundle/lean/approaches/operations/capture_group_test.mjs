import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

// A moved function may capture a binding declared after it. The checker
// rotates the capturer past the captured declaration's initializer, which
// needs both to run without throwing from the states between them.
const effect = '!(function () { globalThis.seen = "prologue"; })();';

function split(input, units, expectedExit) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "capture-group-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, input);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, [entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return { entry, out, verdict: JSON.parse(run.stdout) };
}

for (const [label, input, units] of [
  [
    "a const capturer and its captured const ahead of an effect",
    `${effect} const first = () => second(); const second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a var capturer and its captured var ahead of an effect",
    `${effect} var first = () => second(); var second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a var list whose first declarator captures the second, ahead of an effect",
    `${effect} var first = () => second(), second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a capturer gathered past an unrequested const, ahead of an effect",
    `${effect} const first = () => second(); const middle = [1]; const second = () => "v"; console.log(first(), middle);`,
    [1, 3],
  ],
  [
    "a var capturer gathered past an unrequested var, ahead of an effect",
    `${effect} var first = () => second(); var middle = [1]; var second = () => "v"; console.log(first(), middle);`,
    [1, 3],
  ],
  [
    "a capturer that stays in order, gathered past an unrequested var",
    `var first = () => second(); var middle = [1]; var second = () => "v"; console.log(first(), middle);`,
    [0, 2],
  ],
]) {
  test(`move ${label}`, () => {
    const { entry, out, verdict } = split(input, units, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    // Rotating the group relates normal endings and throws only: a rotated unit's
    // local frame says nothing about a run that stops.
    assert.equal(verdict.guarantee, "endings");
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

for (const [label, input, units, reason] of [
  [
    // The entry calls `first` before `second` exists; in the split it would not throw.
    "a capturer whose captured var an unmoved call reads before its initialization",
    `${effect} var first = () => second(); try { first(); } catch { console.log("early"); } var second = () => "v";`,
    [1, 3],
    /moved region/,
  ],
  [
    // In the split the moved initializer runs first, so the crossed call's
    // write would survive and `first()` would throw.
    "a captured var a crossed call writes before its declaration",
    `${effect} var first = () => second(); var setter = () => { second = 1; }; setter(); var second = () => "v"; console.log(first());`,
    [1, 2, 4],
    /moved region/,
  ],
]) {
  test(`refuse ${label}`, () => {
    const { out, verdict } = split(input, units, 1);
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
  });
}
