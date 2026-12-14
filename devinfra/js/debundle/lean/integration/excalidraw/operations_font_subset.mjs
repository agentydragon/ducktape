import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const dist = path.resolve(process.env.EXCALIDRAW_PACKAGE, "dist");
const entry = "subset-shared.chunk.js";
const operations = fileURLToPath(new URL("font_subset_operations.json", import.meta.url));

async function subsets(entryPath, font) {
  const api = await import(pathToFileURL(entryPath));
  assert.deepEqual(Object.keys(api), ["Commands", "subsetToBase64", "subsetToBinary", "toBase64"]);
  assert.equal(api.Commands.Subset, "SUBSET");
  const results = [];
  for (const glyphs of [[65, 66], [90]]) {
    const bytes = Buffer.from(await api.subsetToBinary(font, glyphs));
    assert.equal(bytes.toString("ascii", 0, 4), "wOF2");
    assert.ok(bytes.length < font.byteLength);
    assert.equal(await api.subsetToBase64(font, glyphs), "data:font/woff2;base64," + bytes.toString("base64"));
    results.push(bytes);
  }
  assert.notDeepEqual(results[0], results[1]);
  return results;
}

if (!process.argv[2] && !process.env.TEST_TMPDIR) throw new Error("supply a fresh output directory");
const workspace = process.argv[2] ?? mkdtempSync(path.join(process.env.TEST_TMPDIR, "font-subset-"));
if (process.argv[2]) mkdirSync(workspace);
writeFileSync(path.join(workspace, "package.json"), JSON.stringify({ type: "module" }));
const out = path.join(workspace, "split");
const original = path.join(dist, "prod", entry);
function run(args, status) {
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, status, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

function expectMissingObject(input, moves, destination) {
  const verdict = run([input, moves, destination], 1);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "reference-world");
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "Object" });
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(destination), false);
  return verdict;
}

// Independent of the package: a spelling alone cannot authorize an intrinsic.
// Moving a local Object must preserve its value. Without that binding the
// same read needs a host answer, even with no calls or Wasm involved.
async function checkBindingResolution() {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "binding-"));
  const input = path.join(root, "entry.mjs");
  const moves = path.join(root, "moves.json");
  writeFileSync(moves, JSON.stringify([{ source: "entry.mjs", target: "part.mjs", units: [0] }]));

  writeFileSync(input, "const Object = 7; export const result = Object;");
  const published = path.join(root, "published");
  const control = run([input, moves, published], 0);
  assert.equal(control.status, "accepted");
  assert.equal(control.mode, "certified-startup");
  assert.equal(control.guarantee, "all-outcomes");
  assert.equal(control.reference.end, "normal");
  assert.equal(control.certificateStartup.candidateCertifiedNormal, true);
  const api = await import(pathToFileURL(path.join(published, "entry.mjs")));
  assert.equal(api.result, 7);

  writeFileSync(input, "const marker = 7; export const result = Object;");
  expectMissingObject(input, moves, path.join(root, "unanswered"));
}

if (!process.argv[2]) await checkBindingResolution();

const strict = expectMissingObject(original, operations, path.join(workspace, "strict"));
assert.equal(strict.guarantee, "all-outcomes");
assert.equal(strict.guarantees.length, JSON.parse(readFileSync(operations, "utf8")).length);
for (const move of strict.guarantees) {
  assert.equal(move.level, "all-outcomes");
  assert.equal(move.coverage, "after-stop");
}
console.log("Strict publication rejected: reference startup stopped on ambient Object; all moves after-stop.");

// Keep the existing split for the real Wasm comparison only.
const verdict = run(["--placement-only", original, operations, out], 0);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "placement-only");
assert.equal(verdict.certificateStartup, undefined);
assert.ok(verdict.modules.length > 1);

// The embedded WOFF2 bindings choose their browser branch when window exists
// and read document.currentScript. Node supplies the actual WebAssembly runtime.
globalThis.window = {};
globalThis.document = { currentScript: null };
const bytes = readFileSync(path.join(dist, "prod/fonts/Assistant/Assistant-Regular.woff2"));
const font = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
assert.deepEqual(await subsets(path.join(out, entry), font), await subsets(original, font));
console.log("Placement preview: AB and Z WOFF2 bytes match the original; no startup certificate.");
