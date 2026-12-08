import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { dump } from "../frontend/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "opaque_initializer");

function run(args, expectedExit) {
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...args], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

function importsOf(file) {
  return dump(readFileSync(file, "utf8"))
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name).toSorted()]);
}

test("move a factory call and a getter, preserving order, receiver, and object identity", () => {
  const source = path.join(fixture, "entry.mjs");
  const host = path.join(fixture, "host.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "opaque-initializer-split");
  const verdict = run([source, path.join(fixture, "operation.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "seed.mjs", "token.mjs"]);

  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [["./token.mjs", ["current", "token"]]]);
  assert.deepEqual(importsOf(path.join(out, "token.mjs")), [["./seed.mjs", ["seed"]]]);
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: "read make true\ncall make true 7\nread current true\nsame object true\n",
    exports: { result: true },
  });
  assert.deepEqual(observeModule(entry, host), original);
});

function operation(units) {
  return { source: "entry.mjs", target: "worker.mjs", units };
}

test("refuse to evaluate the getter before the factory and publish no files", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-getter-"));
  const request = path.join(tmp, "move.json");
  writeFileSync(request, JSON.stringify([operation([2])]));
  const out = path.join(tmp, "out");
  const verdict = run([path.join(fixture, "entry.mjs"), request, out], 1);
  assert.match(verdict.reason, /operation 1: .*source order/);
  assert.equal(existsSync(out), false);
});

function checkAst(source, units, expectedExit) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-input-"));
  const ast = path.join(tmp, "input.json");
  const request = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(request, JSON.stringify([operation(units)]));
  return run([ast, request], expectedExit);
}

test("allow a deferred write co-located with its binding and reject a cross-module write", () => {
  const source = "const n = 7; const value = factory(() => n++); export const result = value;";
  assert.equal(checkAst(source, [0, 1], 0).status, "accepted");
  assert.match(checkAst(source, [0], 1).reason, /assignment to imported binding n/);
});

test("refuse opaque initializers requiring the original module context", () => {
  assert.match(
    checkAst("const value = factory(import.meta.url); export const result = value;", [0], 1).reason,
    /unit 0 uses import\(\) or import\.meta and must stay/
  );
  assert.match(
    checkAst('const value = factory(eval("x")); export const result = value;', [0], 1).reason,
    /direct `eval`/
  );
});
