// Run the complete authored graph and retain the verdict for diagnostics.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { parse } from "yaml";
import { readChunkPaths } from "./chunk_paths.mjs";

// Operations reads chunks staged under stable IDs (`gen_inputs.py`); the
// esbuild output keeps the hashed names its imports use, so it is the graph.
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing esbuild output directory");
const original = readChunkPaths(process.env.EXCALIDRAW_INPUTS);
const specFiles = process.env.EXCALIDRAW_SPEC_FILES.split(" ").map((file) => path.resolve(file));
const specConfig = process.env.EXCALIDRAW_INPUTS.split(" ").find((file) => file.endsWith("/config.yaml"));
assert(specConfig, "missing generated authoring config");
const specTemplate = specFiles.find((file) => file.endsWith("/spec/config_template.yaml"));
assert(specTemplate, "missing authored config template");
const modulesRoot = path.join(path.dirname(specTemplate), "modules");
const publication = process.argv[2] === "--check-publication";
const deployment = specFiles.find((file) => file.endsWith("/spec/deployment.json"));
if (publication) assert(deployment, "missing Window deployment");
const editor = process.argv[2] === "--check-editor";
const leading = process.argv.slice(publication || editor ? 3 : 2);
let config = specConfig;
if (editor) {
  // Keep the original main chunk and its cross-chunk requests. Only the
  // placements inside main are outside this editor equivalence check.
  const graph = parse(readFileSync(specConfig, "utf8"));
  delete graph.module_roots.main;
  graph.import_order.main = [];
  graph.chunk_imports.main = graph.chunk_imports.main.filter(({ chunk }) => chunk);
  config = path.join(process.env.TEST_TMPDIR, "editor.yaml");
  writeFileSync(config, JSON.stringify(graph));
}
const output = path.join(process.env.TEST_TMPDIR, "split");
const args = [
  ...(publication ? ["--renames=on", "--deployment", deployment] : ["--placement-only", "--renames=on"]),
  ...leading,
  "--spec-config",
  config,
  "--modules-root",
  modulesRoot,
  ...Array.from(new Set(Object.values(parse(readFileSync(specTemplate, "utf8")).module_roots))).flatMap((chunk) => [
    "--chunk",
    `${chunk}=${original.get(chunk)}`,
  ]),
  path.join(bundle, "main.js"),
  output,
];
const start = performance.now();
const result = spawnSync(process.env.DEBUNDLE, args, { encoding: "utf8", maxBuffer: 1 << 30 });
const elapsedMs = Math.round(performance.now() - start);
assert.ifError(result.error);
assert.equal(result.signal, null, result.stderr);
const verdict = JSON.parse(result.stdout);
if ((publication || editor) && result.status === 0) {
  const order = (a, b) => a.chunk.localeCompare(b.chunk) || a.owner.localeCompare(b.owner);
  const pin = JSON.parse(readFileSync(new URL("./operations_accepted_placements.json", import.meta.url), "utf8"));
  const placements = verdict.moves.map(({ chunk, owner, units }) => ({ chunk, owner, units }));
  assert.deepEqual(placements.sort(order), pin.filter(({ chunk }) => !editor || chunk !== "main").sort(order));
}
if (editor) {
  assert.equal(result.status, 0, verdict.reason);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes", JSON.stringify(verdict.allOutcomesFailure));
}
if (publication) {
  assert.ok(verdict.reference, verdict.reason);
  assert.equal(verdict.reference.world, "deployment");
  assert.deepEqual(verdict.deployment, JSON.parse(readFileSync(deployment, "utf8")));
  writeFileSync(path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "publication-verdict.json"), result.stdout);
  if (result.status === 0) {
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert(existsSync(path.join(output, "main.js")));
  } else {
    assert.equal(result.status, 1, result.stderr);
    assert.equal(verdict.status, "rejected");
    assert.ok(["all-outcomes", "up-to-stop"].includes(verdict.guarantee));
    if (verdict.reference.end === "stopped") {
      assert.match(verdict.reason, /reference startup stopped at schedule position/);
      assert.ok(verdict.reason.endsWith(verdict.reference.reason));
    } else {
      assert.equal(verdict.reference.end, "normal");
      assert.equal(verdict.guarantee, "up-to-stop");
      assert.match(verdict.reason, /startup requires all-outcomes equivalence/);
    }
    assert.equal(existsSync(output), false);
    assert.equal(verdict.certificateStartup, undefined);
  }
  console.log(JSON.stringify({ status: verdict.status, guarantee: verdict.guarantee, reason: verdict.reason }));
  process.exit(0);
}
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json"),
  JSON.stringify({ ...verdict, elapsedMs })
);
assert.equal(result.status, 0, verdict.reason);
assert.equal(verdict.status, "accepted");
console.log(JSON.stringify({ elapsedMs, owners: verdict.moves.length, guarantee: verdict.guarantee }));
