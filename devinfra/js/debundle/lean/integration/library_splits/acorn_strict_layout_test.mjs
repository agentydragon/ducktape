import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { gunzipSync } from "node:zlib";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";
import { entryGraph } from "./entry_graph.mjs";
import { exercise, smoke } from "./smoke.mjs";
import { moduleBindings } from "./acorn_bindings.mjs";
import { attribute, composeAcorn, sha256 } from "./source_ownership.mjs";

const input = path.resolve(process.argv[2]);
const prefix = input.slice(0, -4);
const json = (file) => JSON.parse(readFileSync(file));
const pin = json(new URL("./source_pins.json", import.meta.url)).acorn;
const program = parseModule(input);
const units = topLevelStatements(program);
assert.equal(sha256(program.sourceText), pin.sha256);
assert.equal(units.length, pin.units);
const map = json(prefix + ".map");
const rollup = JSON.parse(
  gunzipSync(readFileSync(new URL("./results/acorn-8.19.0-rollup-map.json.gz", import.meta.url)))
);
const home = composeAcorn(map.sourcesContent[0], rollup);
const { rows } = attribute("acorn", program.sourceText, units, map, json(prefix + ".meta.json"), (_, point) =>
  home(point)
);

// Compose the two source maps before assigning any unit. Keep the public
// export list in the entry and use first occurrence order for all moves.
const entry = "entry.mjs";
const owners = rows.map(({ classification, originals }, i) => {
  if (i === units.length - 1) {
    assert.equal(units[i].node.type, "ExportNamedDeclaration");
    return entry;
  }
  assert.equal(classification, "source_file");
  return originals[0].file + ".mjs";
});
const order = [...new Set(owners.slice(0, -1))];
assert.equal(order.length, 25);
const imports = new Map([...order, entry].map((owner) => [owner, new Map()]));
for (const [name, { declarations, reads, writes }] of moduleBindings(units)) {
  assert.equal(declarations.size, 1, name);
  const [definition] = declarations;
  const target = owners[definition];
  for (const i of writes) assert.equal(owners[i], target, name);
  for (const i of reads) {
    if (owners[i] === target) continue;
    const dependencies = imports.get(owners[i]);
    if (!dependencies.has(target)) dependencies.set(target, new Set());
    dependencies.get(target).add(name);
  }
}
const moves = order.map((target) => ({
  source: entry,
  target,
  units: owners.flatMap((owner, i) => (owner === target ? [i] : [])),
  importOrder: order.filter((dep) => imports.get(target).has(dep)),
}));
const tmp = process.env.TEST_TMPDIR;
const spec = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "moves.json");
const out = path.join(tmp, "out");
writeFileSync(spec, JSON.stringify(moves));
const result = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", input, spec, out], {
  encoding: "utf8",
});
assert.ifError(result.error);
const verdict = JSON.parse(result.stdout);
assert.equal(result.status, 0, verdict.reason);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
assert.deepEqual(
  verdict.guarantees,
  moves.map((_, i) => ({ operation: i + 1, level: "all-outcomes", coverage: "covered" }))
);
assert.equal(verdict.reference.end, "normal");
assert.equal(verdict.reference.units, units.length - 1);
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.deepEqual(verdict.modules, [entry, ...order]);

const output = path.join(out, entry);
const graph = await entryGraph(output);
assert.deepEqual(new Set(graph.modules.keys()), new Set([entry, ...order]));

// Compare each original unit to its native readback, modulo positions and
// binding metadata (local numbers and module/import classifications change).
function syntax(node) {
  return sha256(
    JSON.stringify(node, (k, v) => (["start", "end", "b", "k", "d", "opaqueCaptures"].includes(k) ? undefined : v))
  );
}
const requests = new Map();
for (const file of [entry, ...order]) {
  const parsed = parseModule(path.join(out, file));
  assert.equal(parsed.sourceText, graph.sources.get(file));
  const nodes = topLevelStatements(parsed).map(({ node }) => node);
  const providers = [];
  while (nodes[0]?.type === "ImportDeclaration") {
    const { source, specifiers } = nodes.shift();
    const provider = path.posix.join(path.posix.dirname(file), source.value);
    providers.push(provider);
    const names = [...(imports.get(file).get(provider) ?? [])].sort();
    assert.deepEqual(
      specifiers.map((s) => [s.imported.name, s.local.name]).sort(),
      names.map((n) => [n, n]),
      file
    );
  }
  // The entry also has bare imports for initialization. Verify their
  // relative order here and the complete evaluation order below.
  const deps = imports.get(file);
  for (const dep of deps.keys()) assert(providers.includes(dep), `missing ${file} -> ${dep}`);
  assert.deepEqual(
    providers,
    order.filter((dep) => (file === entry ? providers.includes(dep) : deps.has(dep))),
    file
  );
  requests.set(file, providers);
  if (file !== entry && nodes.at(-1)?.type === "ExportNamedDeclaration") nodes.pop();
  const expected = units.flatMap(({ node }, i) => (owners[i] === file ? [syntax(node)] : []));
  assert.deepEqual(nodes.map(syntax), expected, file);
}
const evaluated = new Set();
function evaluate(file) {
  if (evaluated.has(file)) return;
  for (const dep of requests.get(file)) {
    assert(file === entry || order.indexOf(dep) < order.indexOf(file), `forward dependency: ${file} -> ${dep}`);
    evaluate(dep);
  }
  evaluated.add(file);
}
evaluate(entry);
assert.deepEqual([...evaluated], [...order, entry]);

const baseline = await smoke("acorn", input);
assert.ok(baseline.ok, baseline.error);
const original = await entryGraph(input);
assert.deepEqual(Object.keys(graph.api), Object.keys(original.api));
for (const api of [original.api, graph.api]) assert.deepEqual(exercise("acorn", api), baseline.value);
assert.deepEqual(await smoke("acorn", output), baseline);

// Disable newline detection in a copy of the recovered provider. The entry
// still loads but its public location API must see the changed live binding.
const provider = "acorn/src/whitespace.js.mjs";
assert(imports.get("acorn/src/locutil.js.mjs").get(provider).has("nextLineBreak"));
const copy = path.join(tmp, "mutant");
cpSync(out, copy, { recursive: true });
writeFileSync(path.join(copy, provider), graph.sources.get(provider) + "\nnextLineBreak = () => -1;\n");
const mutant = await entryGraph(path.join(copy, entry));
const position = ({ api }) => {
  const { line, column } = api.getLineInfo("a\r\nb", 3);
  return [line, column];
};
assert.deepEqual(position(original), [2, 0]);
assert.deepEqual(position(graph), [2, 0]);
assert.deepEqual(position(mutant), [1, 3]);
