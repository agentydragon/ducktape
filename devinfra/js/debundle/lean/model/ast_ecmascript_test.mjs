import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";

function parse(source) {
  const file = path.join(process.env.TEST_TMPDIR, "input.js");
  writeFileSync(file, source);
  return JSON.parse(execFileSync(process.env.TEST262_NATIVE_JS, ["parse", file], { encoding: "utf8" }));
}

function run(mode, program) {
  const file = path.join(process.env.TEST_TMPDIR, "program.jsonl");
  writeFileSync(file, JSON.stringify(program) + "\n");
  return JSON.parse(execFileSync(process.env.TEST262_COREJS, [mode, file], { encoding: "utf8" }));
}

// A recording can make this incorrect assertion pass, but the ECMAScript world computes 65.
const program = parse('if ("A".codePointAt() !== 0) throw "wrong code point";');
const recorded = {
  ...program,
  world: [{ fn: "String.prototype.codePointAt", this: ["s", "A"], args: [], ret: ["d", "0000000000000000"] }],
};
const replay = run("--ast", recorded);
assert.equal(replay.end, "normal", JSON.stringify(replay));
assert.equal(replay.world, "");
assert.equal(replay.left, 0);
const independent = run("--ast-ecmascript", program);
assert.equal(independent.end, "throw");
assert.equal(independent.detail, "string:wrong code point");
const mixed = run("--ast-ecmascript", recorded);
assert.equal(mixed.end, "malformed");
assert.match(mixed.detail, /recording/);

// Missing deployment inputs must stop the run even inside a catch clause.
const unsupported = run("--ast-ecmascript", parse("try { Math.random(); } catch (e) {}"));
assert.equal(unsupported.end, "unknown");
assert.match(unsupported.detail, /Math\.random/);
