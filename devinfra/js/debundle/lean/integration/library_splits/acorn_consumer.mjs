import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";
import { moduleBindings, publicationFor } from "./acorn_bindings.mjs";

const source = process.argv[2];
const digest = (text) => createHash("sha256").update(text).digest("hex");
const original = parseModule(source);
const sourceSha256 = digest(original.sourceText);
assert.equal(sourceSha256, "e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee");
const units = topLevelStatements(original);
assert.equal(units.length, 447);
const bindings = moduleBindings(units);
const deps = units.map(() => new Set());
for (const { declarations, reads, writes } of bindings.values()) {
  const definitions = new Set([...declarations, ...writes]);
  for (const unit of [...reads, ...writes]) {
    for (const origin of definitions) deps[unit].add(origin);
  }
}

// Classify by enclosing variable scope, as in the original projection.
// "call" describes the function body, even if a caller invokes it eagerly.
function globalSites(projectedUnits, ordinals) {
  const sites = [];
  function visit(node, originalUnit, phase) {
    if (!node || typeof node !== "object") return;
    if (node.type === "Identifier" && node.k === "G") sites.push({ name: node.name, originalUnit, phase });
    const nested = ["FunctionExpression", "ArrowFunctionExpression", "FunctionDeclaration"].includes(node.type);
    for (const child of Object.values(node)) visit(child, originalUnit, nested ? "call" : phase);
  }
  projectedUnits.forEach(({ node }, index) => visit(node, ordinals[index], "initialization"));
  return sites;
}

const nearMiss = path.join(process.env.TEST_TMPDIR, "phases.mjs");
writeFileSync(nearMiss, "const eager = String; const later = () => String; function local(String) { return String; }");
assert.deepEqual(globalSites(topLevelStatements(parseModule(nearMiss)), [0, 1, 2]), [
  { name: "String", originalUnit: 0, phase: "initialization" },
  { name: "String", originalUnit: 1, phase: "call" },
]);

const entry = "m1.mjs";
const full = await import(pathToFileURL(source).href);
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const results = [];

async function trial(name, names, observe, expectedOrdinals) {
  const metadata = units.at(-1).node;
  assert.equal(metadata.type, "ExportNamedDeclaration");
  assert.equal(metadata.declaration, null);
  const exports = metadata.specifiers.filter((sp) => names.includes(sp.exported.name));
  assert.deepEqual(exports.map((sp) => sp.exported.name).sort(), [...names].sort());
  const wanted = new Set(exports.map((sp) => bindings.get(sp.local.name).declarations.values().next().value));
  for (const i of wanted) for (const dependency of deps[i]) wanted.add(dependency);
  const ordinals = [...wanted].sort((a, b) => a - b);
  if (expectedOrdinals) assert.deepEqual(ordinals, expectedOrdinals);
  assert(
    ordinals.every((i) => i < Math.floor(units.length / 2)),
    "the declarations must retain their halves owner"
  );
  const body = ordinals.map((i) => {
    const { start, end, node } = units[i];
    assert.equal(node.start, start, "expected a whole source statement");
    assert.equal(node.end, end);
    return original.sourceText.slice(start, end);
  });
  // Retain the original export specifiers, in source order. Drop only the
  // unselected public names, so this entry exposes the original functions.
  const code = body.join("\n") + "\n" + publicationFor(original, metadata, exports);
  const input = path.join(artifacts, name + ".mjs");
  writeFileSync(input, code);
  const projectedUnits = topLevelStatements(parseModule(input));
  assert.equal(projectedUnits.length, body.length + 1);
  const globals = globalSites(projectedUnits, ordinals);
  const placement = {
    entry,
    modules: {
      "m0.mjs": ordinals.map((_, i) => "#" + i),
      [entry]: ["#" + ordinals.length],
    },
    order: ["m0.mjs"],
    sequential: true,
  };
  const spec = path.join(artifacts, name + "-spec.json");
  writeFileSync(spec, JSON.stringify(placement, null, 2));
  const values = observe(full);
  assert.deepEqual(observe(await import(pathToFileURL(input).href)), values);
  const row = {
    name,
    ordinals,
    originalExportRow: units.length - 1,
    sourceSha256,
    projectionSha256: digest(code),
    globals,
    node: values,
  };
  results.push(row);
  console.log(JSON.stringify(row));
  return row;
}

const identifiers = await trial(
  "identifiers",
  ["isIdentifierStart", "isIdentifierChar"],
  ({ isIdentifierStart, isIdentifierChar }) =>
    [
      [36, true], // $
      [48, true], // digit
      [0xb7, true], // middle dot (only a continuation)
      [0x3b1, true], // Greek BMP start
      [0x10400, true], // Deseret astral start
      [0x10400, false], // astral parsing disabled
      [0x1f680, true], // not an identifier
    ].map(([cp, astral]) => [cp, astral, isIdentifierStart(cp, astral), isIdentifierChar(cp, astral)]),
  [0, 1, 2, 3, 8, 9, 10, 11, 12]
);
assert.deepEqual(identifiers.globals, [
  { name: "RegExp", originalUnit: 8, phase: "initialization" },
  { name: "RegExp", originalUnit: 9, phase: "initialization" },
  { name: "String", originalUnit: 11, phase: "call" },
  { name: "String", originalUnit: 12, phase: "call" },
]);

const lineBreak = await trial(
  "line-break-predicate",
  ["isNewLine"],
  ({ isNewLine }) => [0, 10, 13, 32, 0x2028, 0x2029].map((cp) => [cp, isNewLine(cp)]),
  [22]
);
assert.deepEqual(lineBreak.globals, []);

writeFileSync(path.join(artifacts, "acorn-consumer.json"), JSON.stringify(results, null, 2));
