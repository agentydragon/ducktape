import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { dump } from "../../translation/parser.mjs";

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.OPERATIONS, [source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function namedImports(file) {
  return dump(readFileSync(file, "utf8"))
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((specifier) => specifier.local.name)]);
}

function invokeExport(file) {
  const run = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      "const { result } = await import(process.argv[1]); console.log(JSON.stringify([result.name, result(5)]));",
      pathToFileURL(file).href,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return run.stdout;
}

function compareClosures(fixture, expectedOutput) {
  const root = path.join(import.meta.dirname, "fixtures", fixture);
  const source = path.join(root, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, fixture + "-")), "out");
  const verdict = move(source, path.join(root, "operations.json"), out, 0);
  assert.equal(verdict.status, "accepted");
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(namedImports(entry), [["./worker.mjs", ["mul"]]]);
  assert.deepEqual(namedImports(path.join(out, "worker.mjs")), [["./base.mjs", ["scale"]]]);
  assert.equal(invokeExport(source), expectedOutput);
  assert.equal(invokeExport(entry), expectedOutput);
}

test("move a const arrow and call it after module evaluation", () => {
  compareClosures("arrow_closure", '["mul",30]\n');
});

test("move a function declaration whose first call precedes it in the source", () => {
  compareClosures("hoisted_function", '42\n["mul",30]\n');
});

function rejectMove(input, units, reason) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "closure-refusal-"));
  const source = path.join(root, "entry.mjs");
  const operations = path.join(root, "operation.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  assert.match(move(source, operations, out, 1).reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse to split a mutable function binding from a closure that writes it", () => {
  const input = "function next() { return 1; } const reset = () => { next = () => 2; }; export const result = reset;";
  for (const units of [[0], [1]]) {
    rejectMove(input, units, /assignment to imported binding next/);
  }
});

test("refuse a closure that can observe its original module URL", () => {
  rejectMove("const url = () => import.meta.url; export const result = url;", [0], /requires source-module/);
});

test("keep arrow initialization ordered even when the source also contains a hoist", () => {
  rejectMove(
    "const scale = 6; console.log(scale); function foo() { return scale; } const mul = () => foo(); export const result = mul;",
    [0, 2, 3],
    /changes executable source order/
  );
});
