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

test("a closure can move ahead of a regular-expression literal", () => {
  const source = `
    var pattern = /needle/gi;
    var read = (value) => value.length;
    export { pattern, read };
  `;
  run(source, { units: [1], status: 0 });
});

test("an ambient RegExp call cannot use the literal exchange proof", () => {
  const source = `
    var pattern = new RegExp("needle", "gi");
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /requires ordered links or an all-outcomes proof/);
});

test("a literal record can move ahead of a closure that captures it", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: "KeyB", count: 2, enabled: true };
    export const result = code();
  `;
  run(source, { units: [1], status: 0 });
});

test("a closure can move ahead of a record with minified booleans", () => {
  const source = `
    var mask = { north: !0, label: "mask", south: !1 };
    var read = () => 7;
    export const result = [mask.north && !mask.south, read()];
  `;
  run(source, { units: [1], status: 0 });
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
});

test("a negated host call in a record cannot use the literal initializer proof", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: !makeCode() };
    export const result = code();
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /requires ordered links or an all-outcomes proof/);
});

test("a record can cross an alias of an initialized binding in another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var Fonts = implementation;
    var codes = { A: "KeyA" };
    export const result = [Fonts.family, codes.A];
  `;
  run(source, { units: [0, 2], status: 0 });
});

test("an initialized alias can move ahead of the closure that captures it", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var readFamily = () => family.family;
    var family = implementation;
    export const result = readFamily();
  `;
  run(source, { units: [0, 2], status: 0 });
});

test("a closure can move ahead of an initialized alias from another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var family = implementation;
    var readSize = () => 7;
    export const result = [family.family, readSize()];
  `;
  run(source, { units: [0, 2], status: 0 });
});

test("an alias cannot cross the closure initializer that supplies its value", () => {
  const source = `
    var alias = implementation;
    var implementation = () => 7;
    export const result = typeof alias;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
});

test("an alias cannot move past the initializer for its own input", () => {
  const source = `
    var snapshot = codes;
    var codes = { A: "KeyA" };
    export const result = snapshot;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
});

test("two literal record initializers can exchange", () => {
  const source = `
    var first = { label: "first", enabled: true };
    var second = { label: "second", count: 2 };
    export { first, second };
  `;
  run(source, { units: [1], status: 0 });
});

test("a record initializer cannot exchange with a declaration it reads", () => {
  const source = `
    var snapshot = { selected: target };
    var target = { label: "ready" };
    export { snapshot, target };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
});

test("an exchange proved only up to a stop is refused", () => {
  const source = "const a = new WeakMap([]); const b = { k: 2 }; export const result = [a, b];";
  const verdict = run(source, { units: [1], flags: ["--host-promise", "ecmascript"], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /requires ordered links or an all-outcomes proof/);
});
