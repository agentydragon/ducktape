import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { acorn } from "../../translation/parser.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";

const source = "main.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing esbuild output directory");
const entry = path.join(bundle, source);
const bytes = readFileSync(entry);
const { ast } = parseModule(bytes.toString(), acorn.parse);

// Match strokeEllipseWithRotation in the v0.18.1 renderer's interactiveScene.ts.
// The minifier emits the three calls as one comma expression.
const units = topLevelStatements(ast).flatMap(({ node }, ordinal) => {
  const fn = node.declarations?.[0].init;
  if (fn?.type !== "ArrowFunctionExpression" || fn.params.length !== 6 || fn.body.body?.length !== 1) return [];
  const sequence = fn.body.body[0].expression;
  const [receiver] = fn.params;
  if (receiver.type !== "Identifier" || sequence?.type !== "SequenceExpression") return [];
  const canvasCalls = sequence.expressions.map((call) => {
    const callee = call.callee;
    return callee?.type === "MemberExpression" && callee.object.name === receiver.name && !callee.computed
      ? callee.property.name
      : undefined;
  });
  return canvasCalls.join(",") === "beginPath,ellipse,stroke" ? [ordinal] : [];
});
assert.equal(units.length, 1, "expected a unique match for the upstream renderer helper");

const target = "packages/excalidraw/renderer/interactiveScene.mjs";
const request = [{ source, target, units }];
const requestFile = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "operations.json");
writeFileSync(requestFile, JSON.stringify(request) + "\n");
const output = path.join(process.env.TEST_TMPDIR, "split");
const result = spawnSync(process.env.OPERATIONS, [entry, requestFile, output], { encoding: "utf8" });
assert.ifError(result.error);
assert.equal(result.signal, null, result.stderr);
const verdict = JSON.parse(result.stdout);
const report = {
  bytes: bytes.length,
  sha256: createHash("sha256").update(bytes).digest("hex"),
  exit: result.status,
  ...verdict,
};
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "verdict.json"),
  JSON.stringify(report, null, 2) + "\n"
);
console.log(report);

if (verdict.status === "rejected") {
  assert.equal(result.status, 1, result.stderr);
  assert.equal(typeof verdict.reason, "string");
  assert.equal(existsSync(output), false, "a rejected move published output");
} else {
  assert.equal(verdict.status, "accepted");
  assert.equal(result.status, 0, result.stderr);
  assert(existsSync(path.join(output, source)), "accepted move has no entry");
  assert(existsSync(path.join(output, target)), "accepted move has no renderer module");
}
