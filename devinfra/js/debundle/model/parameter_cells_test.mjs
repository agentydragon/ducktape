import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { dump } from "../estree/acorn/parser.mjs";

const file = join(process.env.TEST_TMPDIR, "cells.mjs");
const ast = join(process.env.TEST_TMPDIR, "cells.jsonl");

function check(program) {
  writeFileSync(ast, JSON.stringify(program) + "\n");
  return JSON.parse(execFileSync(process.env.COREJS, ["--ast-ecmascript", ast], { encoding: "utf8" }));
}

function native(source) {
  writeFileSync(file, source);
  execFileSync(process.execPath, [file]);
  const result = spawnSync(process.env.NATIVE_JS, ["parse", file], { encoding: "utf8" });
  if (result.error) throw result.error;
  assert.equal(result.signal, null);
  return result;
}

function refuse(source) {
  const result = native(source);
  assert.equal(result.status, 1);
  assert.equal(result.stdout, "");
  assert.match(result.stderr, /unsupported separate parameter and body bindings: x/);
}

const pair = "const r = f(); if (r[0] !== 1 || r[1] !== 2) throw 'wrong cells';";
for (const source of [
  `function f(x=1,g=()=>x){var x=2;return [g(),x]} ${pair}`,
  `function f(x=1,g=()=>x){if (true) {var x=2;} return [g(),x]} ${pair}`,
  "function f(x=1){var x=2;return x} if(f()!==2) throw 'wrong value';",
]) {
  refuse(source);
  // Independently annotated input also reaches the linked lowerer, bypassing native resolution.
  const result = check(dump(source, { includeOpaqueCaptures: true }));
  assert.equal(result.end, "malformed", JSON.stringify(result));
  assert.match(result.detail, /body var overlaps default parameters or their references/);
}
refuse("function f([x=1]){var x=2;return x} if(f([])!==2) throw 'wrong value';");
refuse("function f(x,{[x]:y}){var x=2;return y} if(f(1,{1:3})!==3) throw 'wrong key';");
refuse("function f(x=1){function x(){} return x} if(typeof f()!=='function') throw 'wrong binding';");

// The callback captures the parameter when the body binds a different name.
// Without a parameter expression var and parameter really do share one cell.
for (const source of [
  `function f(x=1,g=()=>x){var y=2;return [g(),y]} ${pair}`,
  "function f(x){const g=()=>x;var x=2;return g()} if(f(1)!==2) throw 'stale cell';",
]) {
  const result = native(source);
  assert.equal(result.status, 0, result.stderr);
  const run = check(JSON.parse(result.stdout));
  assert.equal(run.end, "normal", JSON.stringify(run));
}
