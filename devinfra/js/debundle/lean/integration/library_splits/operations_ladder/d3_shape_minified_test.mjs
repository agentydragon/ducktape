import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { entryGraph } from "../entry_graph.mjs";
import { buildD3Shape, mappedLayout } from "./d3_shape.mjs";
import { replay } from "./replay.mjs";

// Use the first public spelling for each binding: radialArea and radialLine
// alias areaRadial and lineRadial. Private names are authored for this pin.
function plan(bundle) {
  const { moves, homes } = mappedLayout(bundle);
  const names = new Map();
  for (const { local, exported } of bundle.parsed.body.at(-1).specifiers) {
    if (!names.has(local.name)) names.set(local.name, exported.name);
  }
  const privateNames = JSON.parse(readFileSync(new URL("./d3_shape_private_names.json", import.meta.url)));
  for (const [binding, to] of Object.entries(privateNames)) {
    assert(!names.has(binding), binding);
    names.set(binding, to);
  }
  assert.deepEqual(new Set(names.keys()), new Set(homes.keys()));
  const renames = Array.from(names, ([binding, to]) => ({ op: "rename", module: homes.get(binding), binding, to }));
  return [...moves, ...renames];
}

function consume(api) {
  assert.equal(api.radialArea, api.areaRadial);
  assert.equal(api.radialLine, api.lineRadial);
  return {
    exports: Object.keys(api),
    curve: api.line().curve(api.curveBasis)([
      [0, 0],
      [6, 6],
      [12, 0],
    ]),
    slices: Array.from(api.pie()([1, 2, 3]), api.arc().innerRadius(2).outerRadius(8)),
    marker: api.symbol().type(api.symbolStar).size(24)(),
    layers: JSON.stringify(
      api.stack().keys(["a", "b"]).offset(api.stackOffsetExpand)([
        { a: 2, b: 1 },
        { a: 1, b: 3 },
      ])
    ),
  };
}

const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "d3-min-"));
const deployment = path.join(output, "deployment.json");
writeFileSync(deployment, JSON.stringify({ version: 1, profile: "standalone-ecmascript" }));
const bundle = await buildD3Shape(output, { minify: true });
const operations = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "operations.json");
writeFileSync(operations, JSON.stringify(plan(bundle), null, 2));
const { verdict, graph } = await replay(
  output,
  "d3_shape_minified",
  bundle.source,
  "973c1fd1f377a635db39df5da0900c4a19c1ba7718a96a61cdee78074fac6702",
  consume,
  { flags: ["--deployment", deployment], operations, load: entryGraph }
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.ok(graph.modules.size > 1, "entry did not load a split");
for (const name of ["line", "curveBasis", "arc", "pie", "symbol", "stack"]) {
  assert.equal(graph.api[name].name, name);
}
