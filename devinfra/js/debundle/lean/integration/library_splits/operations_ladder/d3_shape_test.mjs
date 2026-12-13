import assert from "node:assert/strict";
import { appendFileSync, cpSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { replayD3Shape } from "./d3_shape.mjs";

test("recover the full d3-shape entry and every bundled implementation file at its upstream path", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-shape-"));
  const { verdict, out, graph, checkImports } = await replayD3Shape(output);
  assert.equal(verdict.status, "accepted", verdict.reason);

  // The file edges and local names stay identical, but both coordinates
  // now come from the same binding. This still links and evaluates in Node.
  const copy = path.join(output, "wrong-import");
  cpSync(out, copy, { recursive: true });
  const file = "src/line.mjs";
  const target = path.join(copy, file);
  const { body, sourceText } = parseModule(target);
  const point = body.find((n) => n.type === "ImportDeclaration" && n.source.value === "./point.mjs");
  const changed = sourceText.slice(point.start, point.end).replace(/\bx\b/, "y as x");
  writeFileSync(target, sourceText.slice(0, point.start) + changed + sourceText.slice(point.end));
  const mutant = await import(pathToFileURL(path.join(copy, "src/index.mjs")));
  const coordinates = [
    [2, 3],
    [4, 5],
  ];
  assert.notEqual(mutant.line()(coordinates), graph.api.line()(coordinates));
  assert.throws(() => checkImports(file, parseModule(target)), /import bindings: src\/line.mjs from src\/point.mjs/);
});

test("certify source-map ownership at full upstream paths", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-mapped-"));
  const { verdict, out, graph, rejectImports } = await replayD3Shape(output, true);
  assert.equal(verdict.status, "accepted", verdict.reason);

  // Force symbols to snapshot the wye binding before its module initializes.
  const cycle = path.join(output, "early-symbols");
  cpSync(out, cycle, { recursive: true });
  appendFileSync(path.join(cycle, "d3-shape/src/symbol/wye.js.mjs"), '\nimport "../symbol.js.mjs";\n');
  const early = await import(pathToFileURL(path.join(cycle, "entry.mjs")));
  const types = [
    "symbolCircle",
    "symbolCross",
    "symbolDiamond",
    "symbolSquare",
    "symbolStar",
    "symbolTriangle",
    "symbolWye",
  ];
  for (const api of [graph.api, early]) {
    assert.equal(api.symbols.length, types.length);
    for (const [i, type] of types.slice(0, -1).entries()) assert.equal(api.symbols[i], api[type]);
  }
  assert.equal(graph.api.symbols.at(-1), graph.api.symbolWye);
  assert.equal(typeof early.symbolWye.draw, "function");
  assert.equal(early.symbols.at(-1), undefined);
  const refusal = rejectImports({ "d3-shape/src/symbol/wye.js.mjs": ["d3-shape/src/symbol.js.mjs"] });
  assert.match(refusal.scheduleFailure.exactExchange, /cannot exchange units 75 and 76\b/);
});
