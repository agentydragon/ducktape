import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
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
const result = spawnSync(process.env.OPERATIONS, ["--placement-only", original, operations, out], { encoding: "utf8" });
assert.ifError(result.error);
assert.equal(result.status, 0, result.stdout + result.stderr);
const verdict = JSON.parse(result.stdout);
assert.equal(verdict.status, "accepted");
assert.ok(verdict.modules.length > 1);

// The embedded WOFF2 bindings choose their browser branch when window exists
// and read document.currentScript. Node supplies the actual WebAssembly runtime.
globalThis.window = {};
globalThis.document = { currentScript: null };
const bytes = readFileSync(path.join(dist, "prod/fonts/Assistant/Assistant-Regular.woff2"));
const font = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
assert.deepEqual(await subsets(path.join(out, entry), font), await subsets(original, font));
