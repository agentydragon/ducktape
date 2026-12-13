import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { build } from "esbuild";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { entryGraph, isolatedHost } from "../entry_graph.mjs";
import { bindingReferences, checkImports } from "./import_readback.mjs";
import { replay } from "./replay.mjs";

const require = createRequire(import.meta.url);

function statements(source, nodes) {
  return nodes.map(({ start, end }) => source.slice(start, end));
}

function checkPlacement(source, inputs, { out, entry, verdict, input, graph }) {
  assert.equal(input.sources.get("entry.mjs"), source);
  const { body } = parseModule(entry);
  // In the pinned bundle esbuild records the upstream path in each __commonJS
  // factory's method key. The metafile independently enumerates the bundled inputs.
  const wrappers = new Map();
  for (const stmt of body.slice(2, -1)) {
    const init = stmt.declarations[0].init;
    assert.equal(init.callee.name, "__commonJS");
    const input = init.arguments[0].properties[0].key.value;
    assert.ok(!wrappers.has(input), input);
    wrappers.set(input, stmt);
  }
  assert.deepEqual([...wrappers.keys()].sort(), inputs.toSorted());

  const expected = new Map([
    ["runtime.mjs", body.slice(0, 2)],
    ["entry.mjs", body.slice(-1)],
  ]);
  for (const [input, stmt] of wrappers) {
    expected.set(input.replace(/\.js$/, ".mjs"), [stmt]);
  }
  assert.deepEqual(verdict.modules.toSorted(), [...expected.keys()].sort());
  assert.deepEqual([...graph.sources.keys()].sort(), [...expected.keys()].sort());
  const moves = JSON.parse(readFileSync(new URL("./semver.json", import.meta.url)));
  const owners = body.map(() => "entry.mjs");
  const orders = new Map();
  for (const { source, target, units, importOrder = [] } of moves) {
    for (const i of units) {
      assert.equal(owners[i], source);
      owners[i] = target;
    }
    // A second move splits Range back out of Comparator. The source
    // retains its provider priorities and gains a new edge to the target.
    if (source !== "entry.mjs") orders.get(source).push(target);
    orders.set(target, importOrder);
  }
  const edges = bindingReferences(body)
    .map(({ use, definition, name }) => ({ from: owners[use], to: owners[definition], name }))
    .filter((e) => e.from !== e.to);
  // Keep all entry requests, even after the last named use moves out.
  orders.set(
    "entry.mjs",
    moves.map((m) => m.target)
  );
  const verify = (file, program) => {
    const order = orders.get(file);
    const retained =
      file === "entry.mjs" ? order : order.filter((to) => edges.some((e) => e.from === file && e.to === to));
    checkImports(program, file, retained, edges);
  };
  for (const [file, original] of expected) {
    assert.deepEqual(
      body.filter((_, i) => owners[i] === file),
      original,
      file
    );

    const output = path.join(out, file);
    const program = parseModule(output);
    const { sourceText } = program;
    assert.equal(sourceText, graph.sources.get(file), file);
    verify(file, program);
    const executable = program.body.filter(
      (stmt) => stmt.type !== "ImportDeclaration" && !(stmt.type === "ExportNamedDeclaration" && !stmt.declaration)
    );
    assert.deepEqual(statements(sourceText, executable), statements(source, original), file);
  }
  return verify;
}

export async function replaySemver(output) {
  const entry = require.resolve("semver");
  const bundle = await build({
    absWorkingDir: path.dirname(entry),
    entryPoints: [path.basename(entry)],
    bundle: true,
    format: "esm",
    platform: "node",
    target: "es2022",
    write: false,
    metafile: true,
  });
  const result = await replay(
    output,
    "semver",
    bundle.outputFiles[0].text,
    "6ee45bde19d9aea79d4614e4cba31a7cad27dabf3b93d418803593ca65789d4e",
    (entryModule) => {
      assert.deepEqual(Object.keys(entryModule), ["default"]);
      const api = entryModule.default;
      assert.equal(api.SEMVER_SPEC_VERSION, "2.0.0");
      assert.equal(api.satisfies("2.4.1", "^2.3.0"), true);
      assert.equal(api.satisfies("3.0.0", "^2.3.0"), false);
      // The coercion regex uses MAX_SAFE_COMPONENT_LENGTH from internal/constants.js.
      assert.equal(api.coerce("v1234567890123456.2.3")?.version, "1234567890123456.2.3");
      assert.equal(api.coerce("v12345678901234567.2.3")?.version, "2.3.0");
      const range = new api.Range("^2.3.0");
      assert.ok(range.set[0][0] instanceof api.Comparator);
      assert.ok(range.test(new api.SemVer("2.4.1")));
      return Object.keys(api).sort();
    },
    { flags: isolatedHost, load: entryGraph }
  );
  if (result.verdict.status === "accepted") {
    assert.equal(result.verdict.guarantees.length, 48);
    assert.equal(result.verdict.reference.units, 50);
    const checkImports = checkPlacement(bundle.outputFiles[0].text, Object.keys(bundle.metafile.inputs), result);
    const load = (name) => result.graph.modules.get(name).namespace;
    const { default: api } = load("entry.mjs");
    const { require_index } = load("index.mjs");
    const { require_range } = load("classes/range.mjs");
    const { require_comparator } = load("classes/comparator.mjs");
    assert.equal(api, require_index());
    assert.equal(api.Range, require_range());
    assert.equal(api.Comparator, require_comparator());
    const { require_constants } = load("internal/constants.mjs");
    const { require_re } = load("internal/re.mjs");
    const { re, src, t } = require_re();
    assert.equal(api.RELEASE_TYPES, require_constants().RELEASE_TYPES);
    assert.equal(api.re, re);
    assert.equal(api.src, src);
    assert.equal(api.tokens, t);
    return { ...result, checkImports };
  }
  return result;
}
