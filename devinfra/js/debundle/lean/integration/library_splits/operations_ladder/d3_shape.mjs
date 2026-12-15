import assert from "node:assert/strict";
import { copyFileSync, mkdirSync } from "node:fs";
import path from "node:path";
import { build, version } from "esbuild";
import { entryGraph } from "../entry_graph.mjs";
import { replay } from "./replay.mjs";

const upstreamEntry = "d3-shape/src/index.js";
const pathEntry = "d3-path/src/index.js";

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

async function buildD3Shape(output) {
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
    minify: true,
    format: "esm",
    platform: "neutral",
    mainFields: ["module", "main"],
    target: "es2022",
    write: false,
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

  return bundle.outputFiles[0].text;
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

export async function replayD3Shape(output) {
  const source = await buildD3Shape(output);
  const spec = path.join(import.meta.dirname, "../d3_shape");
  return replay(
    output,
    "d3_shape",
    source,
    "973c1fd1f377a635db39df5da0900c4a19c1ba7718a96a61cdee78074fac6702",
    consume,
    { flags: ["--host-promise", "ecmascript"], spec, load: entryGraph }
  );
}
