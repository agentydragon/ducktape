// Compare original, unmodified artifacts independently of the compiled constructors.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, renameSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { acorn } from "../../translation/parser.mjs";
import { topLevelStatements } from "../../translation/scope_metadata.mjs";

const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "identity-"));
const report = { unchanged: {}, controls: {} };
const sorted = (items) => [...items].sort();
const read = (root, file) => readFileSync(path.join(root, file));
const parse = (bytes) => acorn.parse(bytes.toString("utf8"), { ecmaVersion: "latest", sourceType: "module" });
const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");

function write(root, file, bytes) {
  const dest = path.join(root, file);
  mkdirSync(path.dirname(dest), { recursive: true });
  writeFileSync(dest, bytes);
  return dest;
}

function treeFiles(root) {
  return sorted(readdirSync(root, { recursive: true })).filter((file) => {
    const info = lstatSync(path.join(root, file));
    assert(info.isFile() || info.isDirectory(), `unexpected file type: ${file}`);
    return info.isFile();
  });
}

// This compares a selected artifact map, not two deployment environments.
function compare(original, entry, copy, copyEntry) {
  const files = sorted(original.keys());
  assert.equal(copyEntry, entry, "entry route changed");
  assert.deepEqual(treeFiles(copy), files, "file routes changed");
  for (const file of files) assert(read(copy, file).equals(original.get(file)), `bytes changed: ${file}`);
}

function snapshot(name, entry, original) {
  const copy = path.join(tmp, name, "copy");
  const files = sorted(original.keys());
  assert(original.has(entry));
  for (const file of files) write(copy, file, original.get(file));
  compare(original, entry, copy, entry);
  const rows = files.map((file) => {
    const bytes = original.get(file);
    const units = /\.m?js$/.test(file) ? topLevelStatements(parse(bytes)).length : null;
    return { file, bytes: bytes.length, units, sha256: sha256(bytes) };
  });
  report.unchanged[name] = {
    entry,
    unchanged_file_count: rows.length,
    js_file_count: rows.filter((r) => r.units !== null).length,
    bytes: rows.reduce((n, r) => n + r.bytes, 0),
    source_units: rows.reduce((n, r) => n + (r.units ?? 0), 0),
    moved_units: 0,
    new_owners: 0,
    files: rows,
  };
  return copy;
}

const ex = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((p) => p.endsWith("/bundle"));
assert(ex, "missing esbuild output directory");
const exFiles = treeFiles(ex);
const exJs = exFiles.filter((f) => f.endsWith(".js"));
assert.equal(exJs.length, 79);
snapshot("excalidraw", "main.js", new Map(exFiles.map((f) => [f, read(ex, f)])));
const main = read(ex, "main.js").toString("utf8");
assert(main.includes("import.meta"));
assert.match(main, /\b(?:window|document)\b/);
assert(exJs.some((file) => read(ex, file).includes('import("@excalidraw/mermaid-to-excalidraw")')));
const libraries = path.join(tmp, "libraries");
execFileSync(process.env.LIBRARY_PREPARE, [libraries], { stdio: "inherit" });
const variants = readdirSync(libraries)
  .filter((f) => f.endsWith(".mjs"))
  .sort();
assert.deepEqual(
  variants,
  ["acorn", "lodash", "semver", "zod"].flatMap((stem) => [`${stem}.min.mjs`, `${stem}.mjs`])
);
for (const file of variants) {
  snapshot(file, file, new Map([[file, read(libraries, file)]]));
}
assert(parse(read(libraries, "acorn.mjs")).body.some((node) => node.type === "ExportNamedDeclaration"));
const zod = process.env.ZOD_PACKAGE;
assert.equal(JSON.parse(read(zod, "package.json")).version, "4.6.7");
const zodEntry = "v3/index.js";
const zodGraph = new Map();
function collect(file) {
  if (zodGraph.has(file)) return;
  const bytes = read(zod, file);
  zodGraph.set(file, bytes);
  for (const { source } of parse(bytes).body) {
    if (!source) continue;
    assert(source.value.startsWith("./") || source.value.startsWith("../"));
    const target = path.posix.join(path.posix.dirname(file), source.value);
    assert(target.startsWith("v3/"));
    collect(target);
  }
}
collect(zodEntry);
assert.equal(zodGraph.size, 10);
for (const file of ["package.json", "v3/package.json"]) zodGraph.set(file, read(zod, file));
snapshot("published-zod-v3", zodEntry, zodGraph);
// Two native observations disprove inferring unchanged behavior from
// bytes, relative routes, and import spellings across different deployments.
const nativeEntry = "entry.mjs";
const nativeBytes = Buffer.from('export const url = import.meta.url;\nexport { token } from "provider";\n');
const native = new Map([
  [nativeEntry, nativeBytes],
  ["node_modules/provider/package.json", Buffer.from('{"type":"module","exports":"./index.js"}\n')],
  ["node_modules/provider/index.js", Buffer.from("export const token = {};\n")],
]);
const asModule = (root, file) => import(pathToFileURL(path.join(root, file)).href);
const nativeOriginal = path.join(tmp, "native-original");
for (const [file, bytes] of native) write(nativeOriginal, file, bytes);
const nativeCopy = snapshot("native-control", nativeEntry, native);
const originalModule = await asModule(nativeOriginal, nativeEntry);
const copyModule = await asModule(nativeCopy, nativeEntry);
assert.deepEqual(Object.keys(originalModule), ["token", "url"]);
assert.deepEqual(Object.keys(copyModule), Object.keys(originalModule));
assert.notEqual(copyModule.url, originalModule.url);
assert.notEqual(copyModule.token, originalModule.token);
assert.equal(copyModule.token, (await asModule(nativeCopy, "node_modules/provider/index.js")).token);
assert.equal(originalModule.token, (await asModule(nativeOriginal, "node_modules/provider/index.js")).token);
const renamed = "renamed.mjs";
renameSync(path.join(nativeCopy, nativeEntry), path.join(nativeCopy, renamed));
assert(read(nativeCopy, renamed).equals(nativeBytes));
assert.throws(() => compare(native, nativeEntry, nativeCopy, renamed), /entry route changed/);
assert.notEqual((await asModule(nativeCopy, renamed)).url, copyModule.url);
renameSync(path.join(nativeCopy, renamed), path.join(nativeCopy, nativeEntry));
write(nativeCopy, "extra.txt", "extra");
assert.throws(() => compare(native, nativeEntry, nativeCopy, nativeEntry), /file routes changed/);

const exportSource = Buffer.from("export const published = 1;\n");
const renamedExport = Buffer.from("export const otherName = 1;\n");
const exportCopy = snapshot("named-export-control", nativeEntry, new Map([[nativeEntry, exportSource]]));
assert.deepEqual(Object.keys(await asModule(exportCopy, nativeEntry)), ["published"]);
write(exportCopy, nativeEntry, renamedExport);
assert.throws(
  () => compare(new Map([[nativeEntry, exportSource]]), nativeEntry, exportCopy, nativeEntry),
  /bytes changed/
);
assert.deepEqual(Object.keys(await import(pathToFileURL(path.join(exportCopy, nativeEntry)).href + "?edited")), [
  "otherName",
]);
report.controls = {
  renamed_entry: "rejected-by-artifact-comparison; different native metadata URL",
  added_file: "rejected-by-artifact-comparison",
  renamed_export: "rejected-by-artifact-comparison; different native namespace keys",
  relocated_copy: "equal artifact map; different native metadata URL and bare-package live object",
};

write(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "identity-baseline.json", JSON.stringify(report, null, 2) + "\n");
