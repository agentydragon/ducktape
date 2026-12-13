import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";

const source = "main.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing esbuild output directory");
const entry = path.join(bundle, source);
const bytes = readFileSync(entry);
const ast = parseModule(entry);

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
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.equal(verdict.reason, "startup requires all-outcomes equivalence; the final layout proves up-to-stop");
  assert.equal(
    verdict.allOutcomesFailure.reason,
    "move changes executable source order: cannot exchange units 1469 and 1486"
  );
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(output), false, "a rejected move published output");
} else {
  assert.equal(verdict.status, "accepted");
  assert.equal(result.status, 0, result.stderr);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const emitted = path.join(output, source);
  const renderer = path.join(output, target);
  const name = topLevelStatements(ast)[units[0]].node.declarations[0].id.name;
  const imports = parseModule(emitted).body.filter(
    (node) => node.type === "ImportDeclaration" && node.source.value === "./" + target
  );
  assert(imports.some((node) => node.specifiers.some((specifier) => specifier.imported?.name === name)));
  const api = await import(pathToFileURL(renderer).href);
  assert.deepEqual(Object.keys(api), [name]);
  const calls = [];
  api[name](
    {
      beginPath: (...args) => calls.push(["beginPath", ...args]),
      ellipse: (...args) => calls.push(["ellipse", ...args]),
      stroke: (...args) => calls.push(["stroke", ...args]),
    },
    34,
    12,
    7,
    19,
    0.5
  );
  assert.deepEqual(calls, [["beginPath"], ["ellipse", 7, 19, 17, 6, 0.5, 0, 2 * Math.PI], ["stroke"]]);
}
