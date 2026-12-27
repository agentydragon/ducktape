import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { appendFileSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { dump } from "../../estree/acorn/parser.mjs";
import { topLevelStatements } from "../../estree/acorn/scope_metadata.mjs";

const tmp = process.env.TEST_TMPDIR;
const out = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
assert(tmp && out);
const astFile = path.join(tmp, "ast.json");
const outputFile = path.join(out, "lowering-census.jsonl");
writeFileSync(outputFile, "");
const rows = [];
const shard = Number(process.env.TEST_SHARD_INDEX ?? 0);
const shards = Number(process.env.TEST_TOTAL_SHARDS ?? 1);
if (process.env.TEST_SHARD_STATUS_FILE) writeFileSync(process.env.TEST_SHARD_STATUS_FILE, "");
let sourceIndex = 0;
function selected() {
  return sourceIndex++ % shards === shard;
}
function record(row) {
  rows.push(row);
  appendFileSync(outputFile, `${JSON.stringify(row)}\n`);
}
function lower(ast) {
  writeFileSync(astFile, JSON.stringify(ast));
  return JSON.parse(
    execFileSync(process.env.COREJS, ["--lowering-census", astFile], {
      encoding: "utf8",
      maxBuffer: 128 * 1024 * 1024,
    })
  );
}
// Counterfactuals diagnose later blockers, not JavaScript behavior. Replace
// location-sensitive expressions with null.
function stub(ast, kind) {
  const copy = structuredClone(ast);
  function visit(value) {
    if (Array.isArray(value)) return value.map(visit);
    if (!value || typeof value !== "object") return value;
    if (kind === value.type) return { type: "Literal", value: null, lit: "null" };
    for (const [key, child] of Object.entries(value)) value[key] = visit(child);
    return value;
  }
  return visit(copy);
}
function census(corpus, name, ast) {
  const result = lower(ast);
  const retries = {};
  const units = topLevelStatements(ast).map(({ node }) => node);
  for (const kind of ["ImportExpression", "MetaProperty"]) {
    const affected = result.lowering_refusals.filter(({ cause }) => cause?.expression === kind);
    if (!affected.length) continue;
    const ordinals = new Set(affected.map(({ unit }) => unit));
    const body = units.map((unit, i) => {
      if (unit.type === "ImportDeclaration") return unit;
      return ordinals.has(i) ? stub(unit, kind) : { type: "EmptyStatement" };
    });
    const retried = lower({ ...ast, body });
    assert.equal(retried.units, affected.length, `${corpus}/${name}: ${kind}`);
    assert(
      retried.lowering_refusals.every(({ unit }) => ordinals.has(unit)),
      `${corpus}/${name}: ${kind}`
    );
    const errors = new Map(retried.lowering_refusals.map(({ unit, reason }) => [unit, reason]));
    retries[kind] = affected.map(({ unit }) => ({ unit, reason: errors.get(unit) ?? null }));
  }
  record({ corpus, name, ...result, retries });
}
function source(corpus, name, file) {
  let ast;
  const code = readFileSync(file, "utf8");
  try {
    ast = dump(code, { includeOpaqueCaptures: true });
  } catch (error) {
    record({ corpus, name, error: error.message });
    return;
  }
  census(corpus, name, ast);
}
for (const file of process.env.CLI_SOURCES.split(" ").sort()) {
  if (selected()) source("cli", file, file);
}
const libraries = path.join(tmp, "libraries");
mkdirSync(libraries);
execFileSync(process.env.LIBRARY_PREPARE, [libraries], { stdio: "inherit" });
for (const file of readdirSync(libraries)
  .filter((p) => p.endsWith(".mjs"))
  .sort()) {
  if (selected()) source("libraries", file, path.join(libraries, file));
}
const bundle = process.env.KANBAN_WEB_UI;
assert(bundle);
for (const file of readdirSync(bundle, { recursive: true })
  .filter((p) => p.endsWith(".js"))
  .sort()) {
  if (selected()) source("kanban", file, path.join(bundle, file));
}
console.log(`Lowered ${rows.length} files; ${rows.filter((row) => row.error).length} failed`);
