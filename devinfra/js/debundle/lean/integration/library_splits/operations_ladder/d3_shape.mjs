import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { build, version } from "esbuild";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { bindingReferences, checkImports } from "./import_readback.mjs";
import { attribute } from "../source_ownership.mjs";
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

// Module references may become imports and local binder numbers change between files.
function syntax(nodes) {
  const ids = new Map();
  return JSON.parse(
    JSON.stringify(nodes, (key, value) => {
      if (["start", "end", "raw"].includes(key)) return undefined;
      if (key === "k" && value === "V") return "T";
      if (key !== "b") return value;
      if (!ids.has(value)) ids.set(value, ids.size);
      return ids.get(value);
    })
  );
}

function checkPlacement(inputs, { out, verdict }, { body, sourceText }, entryName, moves, moduleName) {
  const contributingInputs = Object.keys(inputs).filter((name) => inputs[name].bytesInOutput > 0);
  assert.deepEqual(
    Object.keys(inputs)
      .filter((name) => inputs[name].bytesInOutput === 0)
      .sort(),
    [pathEntry, upstreamEntry]
  );

  // In this hash-pinned esbuild bundle, path comments are on their own lines
  // between statements. Never scan inside a statement (including template strings).
  const expected = new Map([[entryName, [body.at(-1)]]]);
  const markers = [];
  let statements;
  let end = 0;
  for (const node of body.slice(0, -1)) {
    for (const line of sourceText.slice(end, node.start).split("\n")) {
      if (!line.startsWith("// ")) continue;
      const file = line.slice(3);
      if (!Object.hasOwn(inputs, file)) continue;
      markers.push(file);
      statements = [];
      expected.set(moduleName(file), statements);
    }
    statements.push(node);
    end = node.end;
  }
  assert.deepEqual(markers.sort(), contributingInputs.sort());
  const files = readdirSync(out, { recursive: true, withFileTypes: true })
    .filter((entry) => !entry.isDirectory())
    .map((entry) => path.relative(out, path.join(entry.parentPath, entry.name)))
    .sort();
  assert.deepEqual(files, [...expected.keys()].sort());
  assert.deepEqual(verdict.modules.toSorted(), files);
  // The original public export list stays in the entry. Check each ordinal,
  // including writes such as prototype assignments, against the input markers.
  const owners = new Map([[151, entryName]]);
  for (const { source, target, units } of moves) {
    assert.equal(source, entryName);
    assert.deepEqual(
      units,
      expected.get(target).map((node) => body.indexOf(node)),
      target
    );
    for (const i of units) {
      assert(!owners.has(i));
      owners.set(i, target);
    }
  }
  assert.equal(owners.size, body.length);
  const edges = bindingReferences(body)
    .map(({ use, name, definition }) => ({
      from: owners.get(use),
      to: owners.get(definition),
      name,
    }))
    .filter(({ from, to }) => from !== to);
  const imports = new Map(moves.map(({ target, importOrder }) => [target, importOrder ?? []]));
  imports.set(
    entryName,
    moves.map((m) => m.target).filter((to) => edges.some((e) => e.from === entryName && e.to === to))
  );
  for (const [file, original] of expected) {
    assert.ok(original.length > 0, file);
    const program = parseModule(path.join(out, file));
    checkImports(program, file, imports.get(file), edges);
    const emitted = program.body.filter(
      (stmt) =>
        stmt.type !== "ImportDeclaration" &&
        (file === entryName || stmt.type !== "ExportNamedDeclaration" || stmt.declaration)
    );
    assert.deepEqual(syntax(emitted), syntax(original), file);
  }
  const reached = new Set([entryName]);
  for (const name of reached) for (const provider of imports.get(name)) reached.add(provider);
  assert.deepEqual(reached, new Set(files), "detached output modules");
  return { imports, edges };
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

export async function replayD3Shape(output, sourceFiles = false) {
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
    sourcemap: "external",
    outfile: "bundle.mjs",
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
  const artifact = bundle.metafile.outputs["bundle.mjs"];
  assert.deepEqual(artifact.imports, []);
  assert.deepEqual(Object.keys(artifact.inputs).sort(), inputs.sort());

  const exports = parseModule(path.join(root, upstreamEntry))
    .body.flatMap((stmt) => stmt.specifiers.map(({ exported }) => exported.name))
    .sort();
  const source = bundle.outputFiles.find((f) => f.path.endsWith(".mjs")).text;
  const map = JSON.parse(bundle.outputFiles.find((f) => f.path.endsWith(".map")).text);
  const entryName = sourceFiles ? "entry.mjs" : outputEntry;
  const moduleName = (file) => (sourceFiles ? file + ".mjs" : file.replace(/^d3-shape\//, "").replace(/\.js$/, ".mjs"));
  const input = path.join(output, "bundle.mjs");
  writeFileSync(input, source);
  const parsed = parseModule(input);
  assert.equal(parsed.body.length, 152);
  assert.equal(parsed.body.at(-1).type, "ExportNamedDeclaration");
  let operations = new URL("./d3_shape.json", import.meta.url);
  if (sourceFiles) {
    const units = parsed.body.map((node) => ({ node, start: node.start, end: node.end }));
    const { rows } = attribute("d3-shape", source, units, map, bundle.metafile);
    const owners = rows.map(({ classification, originals }, i) => {
      if (i === 151) {
        assert.equal(classification, "generated");
        return entryName;
      }
      assert.equal(classification, "source_file");
      return moduleName(originals[0].file);
    });
    const order = [...new Set(owners.slice(0, -1))];
    const refs = bindingReferences(parsed.body);
    const moves = order.map((target) => ({
      source: entryName,
      target,
      units: owners.flatMap((owner, i) => (owner === target ? [i] : [])),
      importOrder: order.filter(
        (to) => to !== target && refs.some((r) => owners[r.use] === target && owners[r.definition] === to)
      ),
    }));
    operations = path.join(output, "source-files.json");
    writeFileSync(operations, JSON.stringify(moves));
  }
  const result = await replay(
    output,
    "d3_shape",
    source,
    "a4b7d66db2dfa93ad77a6912cf088851cd8987b26c0e913d44c270ce314850f5",
    (api) => observe(api, exports),
    {
      flags: ["--host-promise", "ecmascript"],
      outputEntry: entryName,
      operations: sourceFiles ? operations : undefined,
    }
  );
  if (result.verdict.status === "accepted") {
    const { verdict } = result;
    assert.equal(verdict.guarantees.length, 52);
    assert.equal(verdict.reference.units, 151);
    const moves = JSON.parse(readFileSync(operations));
    const { imports, edges } = checkPlacement(artifact.inputs, result, parsed, entryName, moves, moduleName);
    return { ...result, checkImports: (file, program) => checkImports(program, file, imports.get(file), edges) };
  }
  return result;
}
