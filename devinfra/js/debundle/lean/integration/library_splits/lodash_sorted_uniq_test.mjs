import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import sortedUniq from "lodash-es/sortedUniq.js";
import { dumpParsed } from "../../translation/annotated_estree.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";

const resolve = createRequire(import.meta.url).resolve;
const manifest = resolve("lodash-es/package.json");
const packageText = readFileSync(manifest, "utf8");
const packageMetadata = JSON.parse(packageText);
const { name, version, type } = packageMetadata;
assert.deepEqual({ name, version, type }, { name: "lodash-es", version: "4.18.1", type: "module" });
const packageRoot = path.dirname(realpathSync(manifest));

const sources = new Map();
for (const [file, size, sha256] of [
  ["_baseSortedUniq.js", 756, "0cb97ac908e675c379134659f8814fd244017ef0c401913c3f6bb6282feb69ef"],
  ["eq.js", 797, "3a51729bde3af1d9bacf9b67e966d8c154e22b02f5e1cecc13f53f7f00889c13"],
  ["sortedUniq.js", 511, "0b23aa21cf887a1db228d20ecc388f5cc4ad6a0f40a3e8935d4aa44410a69c95"],
]) {
  const source = resolve("lodash-es/" + file);
  assert.equal(realpathSync(source), path.join(packageRoot, file));
  const bytes = readFileSync(source);
  assert.equal(bytes.length, size, file);
  assert.equal(createHash("sha256").update(bytes).digest("hex"), sha256, file);
  const parsed = parseModule(bytes.toString("utf8"), acorn.parse, eslintScope);
  assert.deepEqual(parsed.scopes.globalScope.through, [], file);
  sources.set(file, { source, parsed, text: bytes.toString("utf8") });
}

const entry = "_baseSortedUniq.js";
const target = sources.get(entry);
const rows = topLevelStatements(target.parsed.ast).map(({ node }) => node);
assert.deepEqual(
  rows.map(({ type }) => type),
  ["ImportDeclaration", "FunctionDeclaration", "ExportDefaultDeclaration"]
);
assert.equal(rows[0].source.value, "./eq.js");
assert.equal(rows[0].specifiers[0].type, "ImportDefaultSpecifier");
assert.equal(rows[1].id.name, "baseSortedUniq");
assert.equal(rows[2].declaration.name, "baseSortedUniq");

const a = { value: 1 };
const b = { value: 1 };
const input = [-0, 0, NaN, NaN, a, a, b, b];
const uniq = sortedUniq(input);
assert.deepEqual(uniq, [0, NaN, a, b]);
assert.equal(Object.is(uniq[0], +0), true);
assert.equal(uniq[2], a);
assert.equal(uniq[3], b);
assert.notEqual(uniq[2], uniq[3]);
assert.notEqual(uniq, input);
assert.deepEqual(input, [-0, 0, NaN, NaN, a, a, b, b]);
assert.notEqual(sortedUniq([]), sortedUniq([]));

const observed = JSON.parse(
  execFileSync(process.env.LINKED_INPUT_CHECKER, {
    encoding: "utf8",
    input:
      JSON.stringify(
        [...sources].slice(0, 2).map(([entry, { parsed }]) => ({
          kind: "sourceClassification",
          input: { entry, source: dumpParsed(parsed, { includeOpaqueCaptures: true }) },
        }))
      ) + "\n",
  })
);
const [targetShape, providerShape] = observed.map(({ output }) => output);
assert.deepEqual(targetShape.imports, [["eq.js", [["default", "eq"]]]]);
assert.deepEqual(targetShape.units, [0, 1, 2]);
assert.deepEqual(targetShape.exports, [["default", "default"]]);
assert.deepEqual(targetShape.body, [
  { id: 1, bindings: ["baseSortedUniq"], free: ["baseSortedUniq", "eq"], functionDeclaration: true },
  { id: 2, bindings: ["default"], free: ["default", "baseSortedUniq"], functionDeclaration: false },
]);
assert.deepEqual(providerShape.imports, []);
assert.deepEqual(providerShape.units, [0, 1]);
assert.deepEqual(providerShape.exports, [["default", "default"]]);

// The package manifest controls how Node loads the original .js routes.
const prior = path.join(process.env.TEST_TMPDIR, "prior");
mkdirSync(prior);
copyFileSync(manifest, path.join(prior, "package.json"));
for (const [file, { source }] of sources) copyFileSync(source, path.join(prior, file));
const readEntry = spawnSync(process.execPath, ["--check", path.join(prior, "sortedUniq.js")], { encoding: "utf8" });
assert.equal(readEntry.status, 0, readEntry.stderr);
writeFileSync(path.join(prior, "package.json"), JSON.stringify({ ...packageMetadata, type: "commonjs" }));
const commonjsCheck = spawnSync(process.execPath, ["--check", path.join(prior, "sortedUniq.js")], { encoding: "utf8" });
assert.equal(commonjsCheck.status, 1, commonjsCheck.stderr);
assert.match(commonjsCheck.stderr, /Cannot use import statement outside a module/);

const withPackage = {
  ...Object.fromEntries([...sources].map(([file, { text }]) => [file, text])),
  "package.json": packageText,
};
// Existing callers can observe newly added implementation routes in Node.
const caller = "sortedUniq.js";
const observer = `import uniq from "./${entry}"; export default uniq;
export const seesHelper = await import("./sorted-uniq.mjs").then(() => true, () => false);`;
const root = path.join(process.env.TEST_TMPDIR, "observer");
mkdirSync(root);
for (const [file, text] of Object.entries({ ...withPackage, [entry]: target.text, [caller]: observer })) {
  writeFileSync(path.join(root, file), text);
}
function seesHelper(cwd) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "--eval", `import { seesHelper } from "./${caller}"; console.log(seesHelper);`],
    { cwd, encoding: "utf8" }
  ).trim();
}
assert.equal(seesHelper(root), "false");
writeFileSync(path.join(root, "sorted-uniq.mjs"), "export const internal = true;");
assert.equal(seesHelper(root), "true");
console.log(JSON.stringify({ workload: "lodash-es/_baseSortedUniq.js", decoded: observed }));
