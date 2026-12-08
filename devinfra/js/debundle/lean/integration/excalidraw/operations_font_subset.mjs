import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { acorn, eslintScope } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { mappedBindings } from "./mapped_bindings.mjs";

const dist = path.resolve(process.env.EXCALIDRAW_PACKAGE, "dist");
const entry = "subset-shared.chunk.js";
const implementation = "chunk-EIO257PC.js";
const devChunk = path.join(dist, "dev/chunk-OKSO7T74.js");
const operations = fileURLToPath(new URL("font_subset_operations.json", import.meta.url));
const read = (file) => readFileSync(file, "utf8");

function implementationUnits(code) {
  const { ast, scopes } = parseModule(code, acorn.parse, eslintScope);
  const units = topLevelStatements(ast);
  const variables = scopes.scopes.find((scope) => scope.type === "module").variables;
  // Minification joins adjacent declarations and renames their bindings. Compare
  // unit kinds and binding reads by ordinal across the two published builds.
  const declarations = units.slice(1, -1);
  assert.equal(units[0].node.type, "ImportDeclaration");
  assert.equal(units.at(-1).node.type, "ExportNamedDeclaration");
  const signatures = declarations.map(({ node, start, end }) => {
    const reads = variables.filter((variable) =>
      variable.references.some((ref) => ref.isRead() && start <= ref.identifier.start && ref.identifier.end <= end)
    );
    return [
      node.type,
      reads
        .map(({ identifiers: [id] }) => units.findIndex((unit) => unit.start <= id.start && id.end <= unit.end))
        .sort((a, b) => a - b),
    ];
  });
  return { declarations, signatures };
}

function syntax(nodes) {
  return JSON.parse(
    JSON.stringify(nodes, (key, value) => (["start", "end", "range", "raw"].includes(key) ? undefined : value))
  );
}

function checkPlacement(out, modules) {
  const devCode = read(devChunk);
  const prodCode = read(path.join(dist, "prod", implementation));
  assert.equal(
    createHash("sha256").update(prodCode).digest("hex"),
    "6ca0a6b4a49be83ed6beb32f845648ca4927c592cc0f4ba43a909624f5659493"
  );
  const dev = implementationUnits(devCode);
  const prod = implementationUnits(prodCode);
  assert.deepEqual(prod.signatures, dev.signatures);
  const owners = mappedBindings(devCode, JSON.parse(read(devChunk + ".map")));
  assert.equal(owners.length, 19);
  assert.equal(owners.length, dev.declarations.length);
  const expected = new Map();
  for (const [i, { source, binding }] of owners.entries()) {
    const node = dev.declarations[i].node;
    assert.equal((node.id ?? node.declarations[0].id).name, binding);
    assert.match(source, /^\.\.\/\.\.\/subset\/[\w/-]+(?:\.chunk)?\.ts$/);
    const file = source.slice("../../".length, -".ts".length) + ".mjs";
    if (!expected.has(file)) expected.set(file, []);
    expected.get(file).push(prod.declarations[i].node);
  }
  assert.equal(expected.size, 7);
  expected.set(implementation, []);
  assert.deepEqual(modules.toSorted(), [entry, "chunk-ZUYEQ4TG.js", "chunk-SRAX5OIU.js", ...expected.keys()].sort());
  for (const [file, declarations] of expected) {
    const tree = acorn.parse(read(path.join(out, file)), { ecmaVersion: "latest", sourceType: "module" });
    const body = topLevelStatements(tree)
      .map(({ node }) => node)
      .filter(
        (node) => node.type !== "ImportDeclaration" && !(node.type === "ExportNamedDeclaration" && !node.declaration)
      );
    assert.deepEqual(syntax(body), syntax(declarations), file);
  }
}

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
checkPlacement(out, verdict.modules);

// The embedded WOFF2 bindings choose their browser branch when window exists
// and read document.currentScript. Node supplies the actual WebAssembly runtime.
globalThis.window = {};
globalThis.document = { currentScript: null };
const bytes = readFileSync(path.join(dist, "prod/fonts/Assistant/Assistant-Regular.woff2"));
const font = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
assert.deepEqual(await subsets(path.join(out, entry), font), await subsets(original, font));
