// Run the complete authored graph and retain the verdict for diagnostics.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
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
const editor = process.argv[2] === "--check-editor";
const leading = process.argv.slice(editor ? 3 : 2);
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
  "--placement-only",
  "--renames=on",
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
if (editor && result.status === 0) {
  const order = (a, b) => a.chunk.localeCompare(b.chunk) || a.owner.localeCompare(b.owner);
  const pin = JSON.parse(readFileSync(new URL("./operations_accepted_placements.json", import.meta.url), "utf8"));
  const placements = verdict.moves.map(({ chunk, owner, units }) => ({ chunk, owner, units }));
  assert.deepEqual(placements.sort(order), pin.filter(({ chunk }) => chunk !== "main").sort(order));
}
if (editor) {
  assert.equal(result.status, 0, verdict.reason);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");
}
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json"),
  JSON.stringify({ ...verdict, elapsedMs })
);
assert.equal(result.status, 0, verdict.reason);
assert.equal(verdict.status, "accepted");
console.log(JSON.stringify({ elapsedMs, owners: verdict.moves.length, guarantee: verdict.guarantee }));
