import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { build, version } from "esbuild";
import { topLevelStatements } from "../../../frontend/scope_metadata.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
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

// Native module bindings only. A closure reference requires an import too;
// it need not be an eager read or a barrier to a legal schedule.
function bindingReferences(body) {
  const defs = new Map();
  const reads = [];
  function visit(node, i) {
    if (!node || typeof node !== "object") return;
    if (node.type === "Identifier" && node.k === "T") {
      if (node.d === 1) {
        assert(!defs.has(node.name), "ambiguous definition: " + node.name);
        defs.set(node.name, i);
      } else reads.push([i, node.name]);
    }
    for (const child of Object.values(node)) visit(child, i);
  }
  body.forEach(visit);

  const refs = reads.map(([use, name]) => {
    assert(defs.has(name), "missing definition: " + name);
    return { use, name, definition: defs.get(name) };
  });
  return { defs, refs };
}

export async function buildD3Shape(output, { minify = false } = {}) {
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
    minify,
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

  const source = bundle.outputFiles.find((f) => f.path.endsWith(".mjs")).text;
  const map = JSON.parse(bundle.outputFiles.find((f) => f.path.endsWith(".map")).text);
  const input = path.join(output, "bundle.mjs");
  writeFileSync(input, source);
  const parsed = parseModule(input);
  assert.equal(parsed.body.at(-1).type, "ExportNamedDeclaration");
  return { source, map, metafile: bundle.metafile, parsed };
}

export function mappedLayout({ source, map, metafile, parsed }) {
  const units = topLevelStatements(parsed);
  const { rows } = attribute("d3-shape", source, units, map, metafile);
  const owners = rows.map(({ classification, originals }, i) => {
    if (i === units.length - 1) {
      assert.equal(classification, "generated");
      return "entry.mjs";
    }
    assert.equal(classification, "source_file");
    return originals[0].file + ".mjs";
  });
  const order = [...new Set(owners.slice(0, -1))];
  const { defs, refs } = bindingReferences(units.map((u) => u.node));
  const moves = order.map((target) => ({
    source: "entry.mjs",
    target,
    units: owners.flatMap((owner, i) => (owner === target ? [i] : [])),
    importOrder: order.filter(
      (to) => to !== target && refs.some((r) => owners[r.use] === target && owners[r.definition] === to)
    ),
  }));
  const homes = new Map(Array.from(defs, ([binding, i]) => [binding, owners[i]]));
  return { moves, homes };
}

export async function replayD3Shape(output, sourceFiles = false) {
  const bundle = await buildD3Shape(output);
  const entryName = sourceFiles ? "entry.mjs" : outputEntry;
  let operations;
  if (sourceFiles) {
    const { moves } = mappedLayout(bundle);
    operations = path.join(output, "source-files.json");
    writeFileSync(operations, JSON.stringify(moves));
  }
  return replay(
    output,
    "d3_shape",
    bundle.source,
    "a4b7d66db2dfa93ad77a6912cf088851cd8987b26c0e913d44c270ce314850f5",
    (api) =>
      api.line()([
        [0, 0],
        [6, 6],
        [12, 0],
      ]),
    {
      flags: ["--host-promise", "ecmascript"],
      outputEntry: entryName,
      operations,
    }
  );
}
