import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";

function source({ throwMiddle = false, callbackReadsMoved = false } = {}) {
  return [
    "export let live = false;",
    "export let prefix = false;",
    "let calls = 0;",
    "function first() { prefix = true; live = true; return live; }",
    callbackReadsMoved
      ? "function middle() { live = moved === undefined; return live; }"
      : "function middle() { live = false; return live; }",
    throwMiddle ? 'function last() { throw "last call reached"; }' : "function last() { live = true; return live; }",
    `function oracle(callback) { const n = ++calls; ${
      throwMiddle ? 'if (n === 2) { if (!prefix) throw "prefix missing"; throw "middle"; }' : ""
    } return callback(); }`,
    "export const firstResult = oracle(first);",
    "export const middleResult = oracle(middle);",
    "export const lastResult = oracle(last);",
    "var moved = undefined;",
    throwMiddle ? 'throw "suffix reached";' : "export const seen = live;",
  ].join("\n");
}

function run(sourceText) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "var-call-sequence-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, sourceText);
  // Statement 10 is `var moved = undefined` in the fixture above.
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "moved.mjs",
        units: [10],
        importOrder: [],
        imports: { "entry.mjs": ["moved.mjs"] },
      },
    ])
  );
  const result = spawnSync(process.env.DEBUNDLE, [entry, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.mode, "certified-startup");
  if (result.status === 1) {
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  return { entry, out, result, verdict };
}

function observe(file) {
  const probe = [
    "try {",
    "  const namespace = await import(process.argv[1]);",
    '  process.stderr.write(JSON.stringify({ outcome: "normal", exports: { ...namespace } }));',
    "} catch (error) {",
    '  process.stderr.write(JSON.stringify({ outcome: "throw", value: String(error) }));',
    "}",
  ].join("\n");
  const result = spawnSync(process.execPath, ["--input-type=module", "-e", probe, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  return { output: result.stdout, ...JSON.parse(result.stderr) };
}

function movedBeforeCalls(sourceText, root) {
  const rows = sourceText.split("\n");
  const index = rows.findIndex((row) => row.startsWith("var moved = "));
  assert.notEqual(index, -1);
  const [moved] = rows.splice(index, 1);
  const firstCall = rows.findIndex((row) => row.startsWith("export const firstResult ="));
  assert.notEqual(firstCall, -1);
  rows.splice(firstCall, 0, moved);
  const candidate = path.join(root, "candidate.mjs");
  writeFileSync(candidate, rows.join("\n"));
  return candidate;
}

test("strictly accept a var exchange across a three-call chain after an effectful prefix", () => {
  const { entry, out, result, verdict } = run(source());
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "all-outcomes", coverage: "covered" }]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(existsSync(path.join(out, "moved.mjs")));

  const original = observe(entry);
  assert.deepEqual(original, {
    output: "",
    outcome: "normal",
    exports: {
      firstResult: true,
      live: true,
      lastResult: true,
      middleResult: false,
      prefix: true,
      seen: true,
    },
  });
  assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
});

test("keep the strict startup refusal for a middle throw and compare its skipped suffix with Node", () => {
  const throwingSource = source({ throwMiddle: true });
  const { entry, result, verdict } = run(throwingSource);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.reference.end, "threw");
  assert.match(verdict.reason, /reference startup threw/);

  // These sentinels would replace "middle" if the third call or suffix ran.
  const original = observe(entry);
  const candidate = movedBeforeCalls(throwingSource, path.dirname(entry));
  assert.deepEqual(original, {
    output: "",
    outcome: "throw",
    value: "middle",
  });
  assert.deepEqual(observe(candidate), original);
});

test("a var the middle callback reads can move only when its write changes nothing", () => {
  const reads = source({ callbackReadsMoved: true });
  // A hoisted var is already undefined, so writing undefined earlier is harmless.
  const harmless = run(reads);
  assert.equal(harmless.result.status, 0, harmless.result.stdout + harmless.result.stderr);
  const original = observe(harmless.entry);
  assert.equal(original.exports.middleResult, true);
  assert.deepEqual(observe(path.join(harmless.out, "entry.mjs")), original);

  const text = reads.replace("var moved = undefined;", "var moved = true;");
  const { entry, result, verdict } = run(text);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.equal(verdict.refusal.operation, 1);
  assert.equal(verdict.refusal.blocker, "schedule-proof");
  assert.equal(observe(entry).exports.middleResult, true);
  const reordered = movedBeforeCalls(text, path.dirname(entry));
  assert.equal(observe(reordered).exports.middleResult, false);
});

test("a middle write would survive an early undefined initializer", () => {
  const text = source()
    .replace("live = false; return live;", "moved = true; return moved;")
    .replace("seen = live;", "seen = moved === true;");
  const { entry, result, verdict } = run(text);
  assert.equal(result.status, 1);
  assert.match(verdict.reason, /assignment to imported binding moved/);
  assert.equal(observe(entry).exports.seen, false);
  assert.equal(observe(movedBeforeCalls(text, path.dirname(entry))).exports.seen, true);
});
