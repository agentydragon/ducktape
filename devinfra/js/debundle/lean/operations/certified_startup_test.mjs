import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

function run(source, { flags = [], units = [0], status, batch = false }) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "startup-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  const move = { source: "entry.mjs", target: "worker.mjs", units };
  writeFileSync(log, JSON.stringify(batch ? [{ op: "batch", moves: [move] }] : [move]));
  const child = spawnSync(process.env.OPERATIONS, [...flags, entry, log, out], { encoding: "utf8" });
  assert.ifError(child.error);
  assert.equal(child.status, status, child.stdout + child.stderr);
  assert.equal(existsSync(out), status === 0);
  return JSON.parse(child.stdout);
}

const exact = "const x = 42; export { x };";

test("certify normal startup in the reference world", () => {
  const verdict = run(exact, { status: 0 });
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, { end: "normal", world: "reference", candidateCertifiedNormal: true });
  assert.equal(verdict.allOutcomesFailure, undefined);
});

test("single move and one-move batch require the same startup evidence", () => {
  for (const [source, status] of [
    [exact, 0],
    [exact + "throw 1;", 1],
  ]) {
    const single = run(source, { status });
    const graph = run(source, { status, batch: true });
    for (const field of ["status", "guarantee", "guarantees", "certificateStartup"]) {
      assert.deepEqual(graph[field], single[field], field);
    }
    assert.equal(graph.reference.end, single.reference.end);
  }
});

for (const [body, end] of [
  ["typeof missingHost;", "stopped"],
  ["throw 1;", "threw"],
  ["while (true) {}", "stopped"],
]) {
  test(`an exact layout must finish entry execution: ${body}`, () => {
    const verdict = run(exact + body, { status: 1 });
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.reference.end, end);
    assert.equal(verdict.certificateStartup, undefined);
  });
}

test("a closure can move ahead of a regular-expression literal", () => {
  const source = `
    var pattern = /needle/gi;
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an ambient RegExp call cannot use the literal exchange proof", () => {
  const source = `
    var pattern = new RegExp("needle", "gi");
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /startup requires all-outcomes equivalence/);
  const preview = run(source, { units: [1], flags: ["--placement-only"], status: 0 });
  assert.notEqual(preview.guarantee, "all-outcomes");
});

test("a literal record can move ahead of a closure that captures it", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: "KeyB", count: 2, enabled: true };
    export const result = code();
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a closure can move ahead of a record with minified booleans", () => {
  const source = `
    var mask = { north: !0, label: "mask", south: !1 };
    var read = () => 7;
    export const result = [mask.north && !mask.south, read()];
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

const heading = "var heading = [0, -1];";
const readHeading = "var readHeading = () => heading[1];";

for (const [description, first, second] of [
  ["an array of primitive literals can move ahead of a closure that captures it", readHeading, heading],
  ["a closure can move ahead of an array of primitive literals", heading, "var readHeading = () => 7;"],
]) {
  test(description, () => {
    const verdict = run(`${first} ${second} export const result = [heading[1], readHeading()];`, {
      units: [1],
      status: 0,
    });
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  });
}

test("an array that reads the crossed binding cannot use the literal initializer proof", () => {
  const source = `
    var readHeading = () => heading[1];
    var heading = [0, readHeading];
    export const result = heading[1] === readHeading;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("a negated host call in a record cannot use the literal initializer proof", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: !makeCode() };
    export const result = code();
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("a record can cross an alias of an initialized binding in another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var Fonts = implementation;
    var codes = { A: "KeyA" };
    export const result = [Fonts.family, codes.A];
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an initialized alias can move ahead of the closure that captures it", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var readFamily = () => family.family;
    var family = implementation;
    export const result = readFamily();
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a closure can move ahead of an initialized alias from another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var family = implementation;
    var readSize = () => 7;
    export const result = [family.family, readSize()];
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an alias cannot cross the closure initializer that supplies its value", () => {
  const source = `
    var alias = implementation;
    var implementation = () => 7;
    export const result = typeof alias;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("an alias cannot move past the initializer for its own input", () => {
  const source = `
    var snapshot = codes;
    var codes = { A: "KeyA" };
    export const result = snapshot;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("two literal record initializers can exchange", () => {
  const source = `
    var first = { label: "first", enabled: true };
    var second = { label: "second", count: 2 };
    export { first, second };
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a record initializer cannot exchange with a declaration it reads", () => {
  const source = `
    var snapshot = { selected: target };
    var target = { label: "ready" };
    export { snapshot, target };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("a weaker layout refuses even when the source finishes", () => {
  const source = "const a = new WeakMap([]); const b = { k: 2 }; export const result = [a, b];";
  const host = ["--host-promise", "ecmascript"];
  const verdict = run(source, { units: [1], flags: host, status: 1 });
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 0 and 1/);
  assert.deepEqual(verdict.allOutcomesFailure.namedUnits, [
    { id: 0, source: { module: "entry.mjs", position: 0 }, candidate: { module: "entry.mjs", position: 1 } },
    { id: 1, source: { module: "entry.mjs", position: 1 }, candidate: { module: "worker.mjs", position: 0 } },
  ]);
  const preview = run(source, { units: [1], flags: [...host, "--placement-only"], status: 0 });
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
  assert.equal(preview.allOutcomesFailure, undefined);
});

test("report every refused adjacent exchange after an exact schedule refusal", () => {
  const source = `
    const first = new WeakMap([]);
    const second = new WeakMap([]);
    const record = { k: 2 };
    export const result = [first, second, record];
  `;
  const host = ["--host-promise", "ecmascript"];
  const control = run(source, { units: [2], flags: host, status: 1 });
  assert.equal(control.allOutcomesFailure.exchangeInventory, undefined);

  const verdict = run(source, { units: [2], flags: [...host, "--report-exchanges"], status: 1 });
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.allOutcomesFailure.exchangeInventory, {
    checked: 2,
    refusals: [
      [1, 2],
      [0, 2],
    ],
    units: [
      { id: 1, source: { module: "entry.mjs", position: 1 }, candidate: { module: "entry.mjs", position: 2 } },
      { id: 2, source: { module: "entry.mjs", position: 2 }, candidate: { module: "worker.mjs", position: 0 } },
      { id: 0, source: { module: "entry.mjs", position: 0 }, candidate: { module: "entry.mjs", position: 1 } },
    ],
  });
});

test("a normal run must establish the selected host premises", () => {
  const verdict = run(exact, { flags: ["--host-promise", "native-array-iteration"], status: 1 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.match(verdict.reason, /do not establish native-array-iteration/);
});

test("keep-going cannot publish an exact layout that stops", () => {
  const verdict = run(exact + "typeof missingHost;", { flags: ["--keep-going"], status: 1 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "stopped");
});

test("reference startup resumes an array callback after a nested builtin", () => {
  const source = exact + "const log = []; [1, 2].forEach(value => log.push(value));";
  const verdict = run(source, { flags: ["--host-promise", "ecmascript"], status: 0 });
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("reference startup propagates a throw from an array callback", () => {
  const source = exact + "const log = []; [1, 2].forEach(value => { log.push(value); throw value; });";
  const verdict = run(source, { flags: ["--host-promise", "ecmascript"], status: 1 });
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
});
