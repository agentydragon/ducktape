// Run the Lean footprint analysis on dumped bundles and compare with eslint-scope.
//
//   node compare.mjs <bundle.json>...
import { execFileSync } from "node:child_process";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { basename, resolve } from "node:path";
import { acorn, eslintScope } from "../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../frontend/scope_metadata.mjs";
import { scopeFootprints, compareReads } from "./scope_footprints.mjs";
import { statementShape } from "./statement_shape.mjs";

const LOWER = resolve(process.env.LOWER ?? new URL("../.lake/build/bin/lower", import.meta.url).pathname);
const files = process.argv.slice(2);

function closureSizes(fps) {
  const owners = new Map();
  fps.forEach((f, i) => f.defs.forEach((d) => owners.set(d, [...(owners.get(d) ?? []), i])));
  return fps.map((f) => {
    if (f.hoisted) return 0;
    const seen = new Set(f.eager),
      queue = [...f.eager];
    while (queue.length) {
      const u = queue.pop();
      for (const j of owners.get(u) ?? [])
        for (const w of [...fps[j].eager, ...fps[j].lazy])
          if (!seen.has(w)) {
            seen.add(w);
            queue.push(w);
          }
    }
    return seen.size;
  });
}

/** Render the split declarator snippets for the comparison report. */
function unitSource({ node, start, end }, source) {
  const declaration = node.type === "ExportNamedDeclaration" ? node.declaration : node;
  const splitDeclarator = start !== node.start || end !== node.end;
  if (splitDeclarator && declaration?.type === "VariableDeclaration") {
    const prefix = node.type === "ExportNamedDeclaration" ? "export " : "";
    return `${prefix}${declaration.kind} ${source.slice(start, end)};`;
  }
  return source.slice(start, end);
}

const median = (a) => {
  const s = [...a].sort((x, y) => x - y);
  return s.length ? s[s.length >> 1] : 0;
};

const rows = [];
for (const file of files) {
  const dump = JSON.parse(readFileSync(file, "utf8"));
  const parsed = parseModule(dump.sourceText, acorn.parse, eslintScope);
  const units = topLevelStatements(parsed.ast);
  const oracle = scopeFootprints(parsed.scopes, units);
  const t0 = performance.now();
  const out = execFileSync(LOWER, [file], { maxBuffer: 1 << 30, encoding: "utf8" });
  const ms = performance.now() - t0;
  const fps = out
    .trim()
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
  assert.equal(fps.length, units.length, file);
  const n = fps.length;
  let unsound = 0,
    unsoundEager = 0,
    exact = 0,
    extraNames = 0,
    withFallback = 0,
    assigns = 0;
  const examples = [];
  const fallbackTypes = new Map();
  const effShapes = new Map();
  units.forEach((unit, i) => {
    const { node } = unit;
    const src = unitSource(unit, parsed.code);
    const f = fps[i];
    const { miss, missE, extra } = compareReads(oracle[i], f);
    if (miss.length) {
      unsound++;
      if (examples.length < 3)
        examples.push(`stmt ${i} (${node.type}): lean misses ${miss.slice(0, 4)} :: ${src.slice(0, 60)}`);
    }
    if (missE.length) {
      unsoundEager++;
      if (examples.length < 3)
        examples.push(`stmt ${i}: lean calls eager ${missE.slice(0, 4)} lazy :: ${src.slice(0, 60)}`);
    }
    if (!miss.length && !extra.length) exact++;
    extraNames += extra.length;
    if (f.fallback.length) {
      withFallback++;
      f.fallback.forEach((t) => fallbackTypes.set(t, (fallbackTypes.get(t) ?? 0) + 1));
    }
    if (f.assigns.length) assigns++;
    if (f.effect) {
      const shape = statementShape(node);
      effShapes.set(shape, (effShapes.get(shape) ?? 0) + 1);
    }
  });
  const eff = fps.filter((f) => f.effect).length;
  const hoisted = fps.filter((f) => f.hoisted).length;
  const cl = closureSizes(fps);
  rows.push({
    name: basename(file, ".json"),
    n,
    eff,
    inert: n - eff,
    hoisted,
    unsound,
    unsoundEager,
    exactPct: ((100 * exact) / n).toFixed(1),
    extraNames,
    withFallback,
    assigns,
    ms: ms.toFixed(0),
    medClosure: median(cl),
    maxClosure: Math.max(...cl),
  });
  console.log(
    `\n${basename(file)}: top effect shapes: ${[...effShapes]
      .sort((a, b) => b[1] - a[1])
      .slice(0, 5)
      .map(([k, v]) => `${v} ${k}`)
      .join(" ; ")}`
  );
  if (fallbackTypes.size)
    console.log(`  fallback node types: ${[...fallbackTypes].map(([k, v]) => `${k}×${v}`).join(", ")}`);
  examples.forEach((e) => console.log("  !!", e));
}
console.table(
  rows.map(
    ({
      name,
      n,
      inert,
      eff,
      hoisted,
      unsound,
      unsoundEager,
      exactPct,
      withFallback,
      assigns,
      ms,
      medClosure,
      maxClosure,
    }) => ({
      bundle: name,
      stmts: n,
      inert,
      effect: eff,
      hoistedFn: hoisted,
      "unsound(free)": unsound,
      "unsound(eager)": unsoundEager,
      "exact%": exactPct,
      "w/ fallback": withFallback,
      "assigns top-level": assigns,
      "lean ms": ms,
      "closure med": medClosure,
      "closure max": maxClosure,
    })
  )
);
if (rows.some((row) => row.unsound || row.unsoundEager)) throw new Error("missing free or eager reads");
