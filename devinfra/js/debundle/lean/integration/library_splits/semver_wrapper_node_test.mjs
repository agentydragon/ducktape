import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import * as eslintScope from "eslint-scope";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";
import { smoke } from "./smoke.mjs";

const [source] = process.argv.slice(2);
const bytes = readFileSync(source);
const sha256 = createHash("sha256").update(bytes).digest("hex");
assert.equal(sha256, "9a1ab71f40d915f55f3985c314a844d7686f936b1a097dd78ded2c92cf84ba44");
const ast = parseModule(source);
const code = ast.sourceText;
const units = topLevelStatements(ast);
assert.equal(units.length, 59);
assert.equal(units.length, ast.body.length); // Each unit is a whole statement in this bundle.

// eslint-scope uses range to distinguish parameter initializers from the
// function body. Lean omits identifier spans, so give the analyzer traversal
// ordinals (parameters first). Only Lean's start/end are source offsets.
const calls = [];
let position = 0;
function index(node, owner) {
  if (!node || typeof node !== "object") return;
  if (Array.isArray(node)) return node.forEach((child) => index(child, owner));
  if (node.type === "CallExpression" && node.callee.type === "Identifier") calls.push({ owner, callee: node.callee });
  const start = position++;
  const children = node.params ? [node.id, node.params, node.body] : Object.values(node);
  for (const child of children) index(child, owner);
  node.range = [start, position++];
}
ast.body.forEach(index);
const scopes = eslintScope.analyze(ast, { ecmaVersion: 2022, sourceType: "module" });
const moduleScope = scopes.scopes.find((scope) => scope.type === "module");
const declaration = (id) => units[id].node.declarations[0];
const factory = declaration(6);
const helper = declaration(3);
assert.equal(factory.id.name, "__commonJS");
assert.equal(helper.id.name, "__getOwnPropNames");
const loaderScope = scopes.acquire(factory.init.body);
const helperCell = moduleScope.set.get(helper.id.name);
assert(
  loaderScope.through.some(({ resolved, identifier }) => resolved === helperCell && identifier.name === helper.id.name)
);

const callbacks = new Map();
const loaderRows = new Map();
for (const [id, { node }] of units.entries()) {
  const d = node.declarations?.[0];
  if (d?.init?.callee?.name !== factory.id.name) continue;
  const binding = moduleScope.set.get(factory.id.name);
  assert(binding.references.some(({ identifier }) => identifier === d.init.callee));
  const [callback] = d.init.arguments[0].properties;
  assert.equal(d.init.arguments[0].properties.length, 1);
  assert(callback.method && typeof callback.key.value === "string");
  assert(!callbacks.has(callback.key.value));
  const row = { id, binding: d.id.name, callback: callback.key.value };
  callbacks.set(callback.key.value, row);
  loaderRows.set(d.id.name, row);
}
assert.equal(loaderRows.get("require_constants").id, 9);
assert.equal(loaderRows.get("require_semver2").id, 55);
assert.equal(declaration(56).init.arguments[0].callee.name, "require_semver2");
assert.equal(declaration(56).init.callee.name, "__toESM");

assert.equal(loaderRows.size, 47);
const directCalls = [];
for (const { owner, callee } of calls) {
  const row = loaderRows.get(callee.name);
  if (!row) continue;
  const ref = moduleScope.set.get(row.binding).references.find(({ identifier }) => identifier === callee);
  assert.equal(Boolean(ref), callee.k === "T");
  if (ref) directCalls.push({ from: owner, to: row.id, topLevel: ref.from.variableScope === moduleScope });
}
assert.equal(directCalls.length, 125);
assert.deepEqual(
  directCalls.filter((call) => call.topLevel),
  [{ from: 56, to: 55, topLevel: true }]
);

// Run the shipped entry twice, once untouched and once in a realm where the
// captured helper delegates to the original and logs callback selection.
const tmp = process.env.TEST_TMPDIR;
const output = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const baseline = await smoke("semver", source);
assert(baseline.ok, JSON.stringify(baseline));
const traced = path.join(tmp, "traced.mjs");
copyFileSync(source, traced);
// Install the observer only until the entry has captured it and initialized.
// Each run still uses the same pinned source bytes.
async function observedImport(url, onLookup) {
  const descriptor = Object.getOwnPropertyDescriptor(Object, "getOwnPropertyNames");
  Object.defineProperty(Object, "getOwnPropertyNames", {
    ...descriptor,
    value(value) {
      const keys = Reflect.apply(descriptor.value, this, [value]);
      const row = keys.length === 1 ? callbacks.get(keys[0]) : undefined;
      if (row) onLookup(row.id);
      return keys;
    },
  });
  try {
    return await import(url);
  } finally {
    Object.defineProperty(Object, "getOwnPropertyNames", descriptor);
  }
}

const tracedUrl = pathToFileURL(traced).href;
const callbackLookups = [];
const actual = await observedImport(tracedUrl, (id) => callbackLookups.push(id));
assert.deepEqual(Object.keys(actual), ["semver"]);
const duringImport = callbackLookups.slice();
assert.equal(duringImport[0], 55);
assert.deepEqual(duringImport.slice(0, 3), [55, 11, 9]);
assert.deepEqual(
  [...duringImport].sort((a, b) => a - b),
  [...loaderRows.values()].map(({ id }) => id)
);
assert.equal((await import(tracedUrl)).semver, actual.semver);
assert.equal(actual.semver.valid("1.2.3"), "1.2.3");
assert.equal(actual.semver.satisfies("1.2.3", "^1.0.0"), true);
assert.deepEqual(await smoke("semver", traced), baseline);
const afterImport = callbackLookups.slice(duringImport.length);
assert.deepEqual(afterImport, []);
console.log(
  JSON.stringify({ loaderCount: loaderRows.size, directCalls: directCalls.length, duringImport, afterImport })
);

// Throw from the captured lookup at the first constants load in the actual
// import chain. The failed ESM evaluation remains observable on a second
// import of the same URL, even though CommonJS resets its private cache.
const eagerFailure = new Error("captured lookup threw while loading constants");
const abruptLookups = [];
const failedUrl = tracedUrl + "?throw";
await assert.rejects(
  observedImport(failedUrl, (id) => {
    abruptLookups.push(id);
    if (id === 9) throw eagerFailure;
  }),
  (error) => error === eagerFailure
);
assert.deepEqual(abruptLookups, [55, 11, 9]);
await assert.rejects(import(failedUrl), (error) => error === eagerFailure);
assert.deepEqual(abruptLookups, [55, 11, 9]);
const fresh = await import(tracedUrl + "?fresh");
assert.equal(fresh.semver.valid("1.2.3"), "1.2.3");

// Moving declarations can renumber local binders. Keep resolution classes and names.
const syntax = (node) =>
  JSON.stringify(node, (key, value) => (["start", "end", "range", "b"].includes(key) ? undefined : value));

// Add a test-only closure which can rebind the existing lexical cell before
// the actual first load. Keep all 59 original units in their original order.
const liveDir = path.join(output, "live-rebind");
mkdirSync(liveDir);
const liveName = "semver-live-rebind.mjs";
const controlsName = "semver_wrapper_controls.mjs";
const controlSource = new URL("./semver_wrapper_controls.mjs", import.meta.url);
copyFileSync(controlSource, path.join(liveDir, controlsName));
const livePath = path.join(liveDir, liveName);
const entry = units[56].start;
writeFileSync(
  livePath,
  `import { installLiveProbe } from "./${controlsName}";
${code.slice(0, entry)}
installLiveProbe(__getOwnPropNames, (replacement) => { __getOwnPropNames = replacement; });
${code.slice(entry)}`
);
const liveUnits = topLevelStatements(parseModule(livePath));
assert.equal(liveUnits.length, units.length + 2);
assert.deepEqual(
  liveUnits.filter((_, i) => i !== 0 && i !== 57).map(({ node }) => syntax(node)),
  units.map(({ node }) => syntax(node))
);
const { configureLiveProbe } = await import(pathToFileURL(path.join(liveDir, controlsName)).href);
const liveUrl = pathToFileURL(livePath).href;

// #11 calls constants before any other dependency. Its lookup rebinds the
// helper before the first constants call, which reaches the throwing helper.
const cold = configureLiveProbe(callbacks, 11);
await assert.rejects(import(liveUrl + "?cold"), (error) => error === cold.failure);
assert.deepEqual(cold.trace, { before: [55, 11], after: [9] });

// #11 calls #10 after #9 returns. Rebind at #10 instead; the later #9 calls
// must hit the filled cache. #55's public SEMVER_SPEC_VERSION uses #9's value.
const warm = configureLiveProbe(callbacks, 10);
const live = await import(liveUrl);
assert.equal(live.semver.SEMVER_SPEC_VERSION, "2.0.0");
assert.equal((await import(liveUrl)).semver, live.semver);
assert.deepEqual(await smoke("semver", livePath), baseline);
assert.deepEqual(warm.trace, { before: duringImport.slice(0, 4), after: duringImport.slice(4) });

// Project the original capture, factory and first loader into a test driver.
// Reparse emitted bytes before running the private controls.
const projectionIds = [3, 6, 9];
const projectionDir = path.join(output, "projection");
mkdirSync(projectionDir);
const projectionPath = path.join(projectionDir, "semver-projection.mjs");
const statements = projectionIds.map((i) => code.slice(units[i].start, units[i].end));
writeFileSync(
  projectionPath,
  `${statements.join("\n")}
import { observe } from "./${controlsName}";
observe(__commonJS, require_constants);
`
);
const parsedProjection = parseModule(projectionPath);
const printedUnits = topLevelStatements(parsedProjection);
assert.equal(printedUnits.length, projectionIds.length + 2);
for (const [index, ordinal] of projectionIds.entries()) {
  const { node, start, end } = printedUnits[index];
  assert.equal(parsedProjection.sourceText.slice(start, end), statements[index]);
  assert.equal(syntax(node), syntax(units[ordinal].node));
}
copyFileSync(controlSource, path.join(projectionDir, controlsName));
const controlRun = JSON.parse(execFileSync(process.execPath, [projectionPath], { encoding: "utf8" }));

writeFileSync(
  path.join(output, "semver-wrapper-node.json"),
  JSON.stringify(
    {
      original: { sha256, units: units.length, directCalls, loaderRows: [...loaderRows.values()] },
      reached: {
        duringImport,
        afterImport,
        abruptImport: { lookups: abruptLookups, sameErrorOnRepeatImport: true, freshImport: "1.2.3" },
      },
      liveRebind: { originalUnits: units.length, cold: cold.trace, warm: warm.trace },
      projection: {
        units: projectionIds,
        controls: controlRun,
        readback: "matching initializers and exact factory source",
      },
      node: { api: Object.keys(actual), baseline },
    },
    null,
    2
  )
);
