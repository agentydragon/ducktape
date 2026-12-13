import { isDeepStrictEqual } from "node:util";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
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
// In this pinned, dependency-first layout every move takes the next
// contiguous group. Predict the entry requests before inspecting the output.
const dependencies = new Map(moves.map(({ target, importOrder }) => [target, importOrder]));
function schedule(roots, requests) {
  const done = new Set();
  function visit(file) {
    if (done.has(file)) return;
    for (const dep of requests.get(file)) visit(dep);
    done.add(file);
  }
  roots.forEach(visit);
  return [...done];
}
assert.deepEqual(
  moves.flatMap((m) => m.units),
  units.slice(0, -1).map((_, i) => i)
);
let retained = [];
for (const [i, move] of moves.entries()) {
  const moved = order.slice(0, i + 1);
  assert(move.importOrder.every((dep) => order.indexOf(dep) < i));
  // The entry still contains all later groups plus the export list. Start
  // with their named dependencies, then request all unreachable owners.
  const remaining = [...order.slice(i + 1), entry];
  const named = moved.filter((dep) => remaining.some((file) => imports.get(file).has(dep)));
  const reached = new Set(schedule(named, dependencies));
  const plain = moved.filter((dep) => named.includes(dep) || !reached.has(dep));
  // For this bundle a changed schedule needs the preceding entry requests
  // back as bare imports. The combined order must restore the entire prefix.
  const plainOrder = schedule(plain, dependencies);
  retained = isDeepStrictEqual(plainOrder, moved)
    ? plain
    : moved.filter((dep) => plain.includes(dep) || retained.includes(dep));
  assert.deepEqual(schedule(retained, dependencies), moved);
}
dependencies.set(entry, retained);

const tmp = process.env.TEST_TMPDIR;
function runOperations(name, request, expectedStatus) {
  const spec = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, name + ".json");
  const out = path.join(tmp, name);
  writeFileSync(spec, JSON.stringify(request));
  const result = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", input, spec, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  const verdict = JSON.parse(result.stdout);
  assert.equal(result.status, expectedStatus, verdict.reason);
  return { verdict, out };
}

const { verdict, out } = runOperations("moves", moves, 0);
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
function readImports(file, nodes) {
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
  return providers;
}
function checkRequests(file, providers) {
  assert.deepEqual(providers, dependencies.get(file), `import requests for ${file}`);
}
const requests = new Map();
for (const file of [entry, ...order]) {
  const parsed = parseModule(path.join(out, file));
  assert.equal(parsed.sourceText, graph.sources.get(file));
  const nodes = topLevelStatements(parsed).map(({ node }) => node);
  const providers = readImports(file, nodes);
  checkRequests(file, providers);
  requests.set(file, providers);
  if (file !== entry && nodes.at(-1)?.type === "ExportNamedDeclaration") nodes.pop();
  const expected = units.flatMap(({ node }, i) => (owners[i] === file ? [syntax(node)] : []));
  assert.deepEqual(nodes.map(syntax), expected, file);
}
assert.deepEqual(schedule([entry], requests), [...order, entry]);

const baseline = await smoke("acorn", input);
assert.ok(baseline.ok, baseline.error);
const original = await entryGraph(input);
assert.deepEqual(Object.keys(graph.api), Object.keys(original.api));
for (const api of [original.api, graph.api]) assert.deepEqual(exercise("acorn", api), baseline.value);
assert.deepEqual(await smoke("acorn", output), baseline);

// These retained imports can each disappear without changing the DFS
// evaluation order. Node and named bindings alone cannot detect the loss.
const bare = retained.filter((dep) => !imports.get(entry).has(dep));
const redundant = bare.filter((dep) => {
  const without = retained.filter((file) => file !== dep);
  return isDeepStrictEqual(schedule(without, dependencies), order);
});
assert.deepEqual(redundant, ["acorn/src/parseutil.js.mjs", "acorn/src/regexp.js.mjs"]);
const published = parseModule(output);
for (const dep of redundant) {
  const node = published.body.find(
    (n) => n.type === "ImportDeclaration" && path.posix.normalize(n.source.value) === dep
  );
  assert.equal(node.specifiers.length, 0);
  const dir = path.join(tmp, "without-" + path.basename(dep));
  cpSync(out, dir, { recursive: true });
  const file = path.join(dir, entry);
  writeFileSync(file, published.sourceText.slice(0, node.start) + published.sourceText.slice(node.end));
  const changed = await entryGraph(file);
  assert.deepEqual(new Set(changed.modules.keys()), new Set(graph.modules.keys()));
  assert.deepEqual(exercise("acorn", changed.api), baseline.value);
  assert.deepEqual(await smoke("acorn", file), baseline);
  const nodes = parseModule(file).body;
  const providers = readImports(entry, nodes);
  assert.deepEqual(nodes.map(syntax), [syntax(units.at(-1).node)]);
  assert.deepEqual(schedule(providers, requests), order);
  assert.throws(() => checkRequests(entry, providers), /import requests for entry.mjs/);
}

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

// Leave only the version initializer behind on the last move. The index
// must now read it from the still-evaluating entry when it builds Parser.acorn.
const index = moves.at(-1);
const [version, ...rest] = index.units;
const early = { ...index, units: rest, importOrder: [...index.importOrder, entry] };
const rejected = runOperations("early-index", [...moves.slice(0, -1), early], 1);
assert.equal(rejected.verdict.status, "rejected");
assert.equal(rejected.verdict.certificateStartup, undefined);
assert.equal(existsSync(rejected.out), false);
const { refusal } = rejected.verdict;
assert.equal(refusal.operation, moves.length);
// The first attempt also reorders earlier providers. With entry requests
// retained, the failed exchange isolates the version read.
const failure = refusal.retainedRequestsFailure;
assert.equal(failure.stage, "schedule");
assert.match(failure.scheduleFailure.exactExchange, /cannot exchange units 441 and 442/);
assert.deepEqual(
  failure.scheduleFailure.namedUnits.map(({ id, candidate }) => [id, candidate.module]),
  [
    [version, entry],
    [rest[0], index.target],
  ]
);

// Recreate that cycle independently in a copy of the accepted graph.
const cycle = path.join(tmp, "cycle");
cpSync(out, cycle, { recursive: true });
const { node } = units[version];
const declaration = program.sourceText.slice(node.start, node.end);
const fromIndex = published.body.find((n) => n.type === "ImportDeclaration" && n.source.value === "./" + index.target);
const keep = fromIndex.specifiers
  .map((s) => s.local.name)
  .filter((name) => name !== "version")
  .join(", ");
const indexSource = graph.sources.get(index.target);
const indexExports = parseModule(path.join(out, index.target)).body.at(-1);
assert.equal(indexExports.type, "ExportNamedDeclaration");
const request = path.posix.relative(path.posix.dirname(index.target), entry);
writeFileSync(
  path.join(cycle, index.target),
  indexSource.slice(0, indexExports.start).replace(declaration, `import {version} from "${request}";`) +
    `export {${keep}};\n`
);
writeFileSync(
  path.join(cycle, entry),
  published.sourceText.slice(0, fromIndex.start) +
    `import {${keep}} from "${fromIndex.source.value}";\n${declaration}` +
    published.sourceText.slice(fromIndex.end)
);
const changed = await entryGraph(path.join(cycle, entry));
assert.deepEqual(new Set(changed.modules.keys()), new Set(graph.modules.keys()));
for (const { api } of [original, graph, changed]) assert.equal(api.version, "8.19.0");
for (const { api } of [original, graph]) assert.equal(api.Parser.acorn.version, api.version);
assert(Object.hasOwn(changed.api.Parser.acorn, "version"));
assert.equal(changed.api.Parser.acorn.version, undefined);
