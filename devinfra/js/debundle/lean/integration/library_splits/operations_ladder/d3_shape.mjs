import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { parse } from "acorn";
import { build, version } from "esbuild";
import { replay } from "./replay.mjs";

const upstreamEntry = "d3-shape/src/index.js";
const pathEntry = "d3-path/src/index.js";
const outputEntry = "src/index.mjs";

function stageSources(root, name, sources) {
  return sources.split(" ").map((src) => {
    const relative = src.match(/(?:^|\/)(src\/.+\.js)$/)?.[1];
    assert.ok(relative, src);
    const input = path.join(name, relative);
    const target = path.join(root, input);
    mkdirSync(path.dirname(target), { recursive: true });
    copyFileSync(src, target);
    return input;
  });
}

function parseModule(source, onComment) {
  return parse(source, { sourceType: "module", ecmaVersion: 2022, onComment }).body;
}

// Compare entire statements regardless of source offsets or token spelling.
function withoutLocations(nodes) {
  return JSON.parse(JSON.stringify(nodes, (key, value) => (["start", "end", "raw"].includes(key) ? undefined : value)));
}

function checkPlacement(source, inputs, { out, verdict }) {
  const markers = [];
  const body = parseModule(source, (block, text, _start, end) => {
    const file = text.trim();
    if (!block && Object.hasOwn(inputs, file)) markers.push({ file, end });
  });
  const contributingInputs = Object.keys(inputs).filter((name) => inputs[name].bytesInOutput > 0);
  assert.deepEqual(
    Object.keys(inputs)
      .filter((name) => inputs[name].bytesInOutput === 0)
      .sort(),
    [pathEntry, upstreamEntry]
  );
  assert.deepEqual(markers.map(({ file }) => file).sort(), contributingInputs.sort());

  // The pinned esbuild output groups consecutive executable statements under source
  // path comments. Its export list is synthetic and belongs to the public index.
  const expected = new Map([[outputEntry, [body.at(-1)]]]);
  let statement = 0;
  for (const [index, { file, end }] of markers.entries()) {
    const stop = markers[index + 1]?.end ?? body.at(-1).start;
    const statements = [];
    while (statement < body.length && body[statement].start < stop) {
      assert.ok(body[statement].start >= end, file);
      statements.push(body[statement++]);
    }
    assert.ok(statements.length > 0, file);
    expected.set(file.replace(/^d3-shape\//, "").replace(/\.js$/, ".mjs"), statements);
  }
  assert.equal(statement, body.length - 1);
  const files = readdirSync(out, { recursive: true, withFileTypes: true })
    .filter((entry) => !entry.isDirectory())
    .map((entry) => path.relative(out, path.join(entry.parentPath, entry.name)))
    .sort();
  assert.deepEqual(files, [...expected.keys()].sort());
  assert.deepEqual(verdict.modules.toSorted(), files);
  for (const [file, original] of expected) {
    const emitted = parseModule(readFileSync(path.join(out, file), "utf8")).filter(
      (stmt) =>
        stmt.type !== "ImportDeclaration" &&
        (file === outputEntry || stmt.type !== "ExportNamedDeclaration" || stmt.declaration)
    );
    assert.deepEqual(withoutLocations(emitted), withoutLocations(original), file);
  }
}

function observe(api, exports) {
  assert.deepEqual(Object.keys(api), exports);
  assert.equal(api.areaRadial, api.radialArea);
  assert.equal(api.lineRadial, api.radialLine);

  const points = [
    [0, 0],
    [6, 6],
    [12, 12],
    [18, 0],
  ];
  const calls = [];
  const context = Object.fromEntries(
    ["moveTo", "lineTo", "bezierCurveTo", "closePath"].map((method) => [
      method,
      function (...args) {
        assert.equal(this, context);
        calls.push([method, ...args]);
      },
    ])
  );
  const contextual = api.line().curve(api.curveBasis).context(context);
  assert.equal(contextual(points.slice(0, 3)), undefined);
  assert.deepEqual(calls, [
    ["moveTo", 0, 0],
    ["lineTo", 1, 1],
    ["bezierCurveTo", 2, 2, 4, 4, 6, 6],
    ["bezierCurveTo", 8, 8, 10, 10, 11, 11],
    ["lineTo", 12, 12],
  ]);
  assert.equal(api.line()(points), "M0,0L6,6L12,12L18,0");

  const arcs = api.pie().padAngle(0.1)([1, 2, 3]);
  const arc = api.arc().innerRadius(2).outerRadius(8).cornerRadius(1);
  const radial = points.map(([angle, radius]) => [angle / 10, radius + 1]);
  const link = { source: [0, 2], target: [1, 4] };
  const rows = [
    { a: -2, b: 3, c: 1 },
    { a: 1, b: 1, c: 4 },
    { a: 2, b: 3, c: 1 },
  ];
  const stack = () => api.stack().keys(["a", "b", "c"]);
  assert.deepEqual([...stack().offset(api.stackOffsetDiverging)(rows)[0][0]], [-2, 0]);

  // Each of these public families has implementation code in a distinct upstream file.
  return {
    arcs: arcs.map((datum) => [arc(datum), arc.centroid(datum)]),
    area: api.area().curve(api.curveMonotoneX).y0(-2)(points),
    areaRadial: api.areaRadial().innerRadius(1)(radial),
    lineRadial: api.lineRadial().curve(api.curveBasis)(radial),
    pointRadial: api.pointRadial(Math.PI / 2, 5),
    links: [api.linkHorizontal()(link), api.linkVertical()(link), api.linkRadial()(link)],
    curves: exports.filter((name) => name.startsWith("curve")).map((name) => api.line().curve(api[name])(points)),
    symbols: exports
      .filter((name) => name.startsWith("symbol") && name !== "symbol" && name !== "symbols")
      .map((name) => {
        assert.ok(api.symbols.includes(api[name]));
        return api.symbol().type(api[name]).size(24)();
      }),
    stacks: exports
      .filter((name) => name.startsWith("stackOffset"))
      .map((name) => stack().order(api.stackOrderInsideOut).offset(api[name])(rows)),
    orders: exports
      .filter((name) => name.startsWith("stackOrder"))
      .map((name) =>
        stack()
          .order(api[name])(rows)
          .map(({ index }) => index)
      ),
  };
}

export async function replayD3Shape(output) {
  assert.equal(version, "0.28.2");
  const root = path.join(output, "d3-sources");
  const inputs = [
    ...stageSources(root, "d3-shape", process.env.D3_SHAPE_SOURCES),
    ...stageSources(root, "d3-path", process.env.D3_PATH_SOURCES),
  ];
  const bundle = await build({
    absWorkingDir: root,
    entryPoints: [upstreamEntry],
    bundle: true,
    format: "esm",
    platform: "neutral",
    mainFields: ["module", "main"],
    target: "es2022",
    write: false,
    metafile: true,
    plugins: [
      {
        name: "pinned-d3-path",
        setup(builder) {
          builder.onResolve({ filter: /^d3-path$/ }, () => ({ path: path.join(root, pathEntry) }));
        },
      },
    ],
  });
  const [artifact] = Object.values(bundle.metafile.outputs);
  assert.deepEqual(artifact.imports, []);
  assert.deepEqual(Object.keys(artifact.inputs).sort(), inputs.sort());

  const exports = parseModule(readFileSync(path.join(root, upstreamEntry), "utf8"))
    .flatMap((stmt) => stmt.specifiers.map(({ exported }) => exported.name))
    .sort();
  const source = bundle.outputFiles[0].text;
  const result = await replay(
    output,
    "d3_shape",
    source,
    "a4b7d66db2dfa93ad77a6912cf088851cd8987b26c0e913d44c270ce314850f5",
    (api) => observe(api, exports),
    outputEntry
  );
  if (result.verdict.status === "accepted") checkPlacement(source, artifact.inputs, result);
  return result;
}
