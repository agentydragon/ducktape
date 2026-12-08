import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { acorn, eslintScope } from "../../translation/parser.mjs";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle);
const entry = "chunk-PN7KOLDJ.js";
const scroll = "packages/excalidraw/scene/scroll.mjs";
const source = path.join(bundle, entry);
const code = readFileSync(source, "utf8");
const sha256 = (value) => createHash("sha256").update(value).digest("hex");
const hashes = JSON.parse(readFileSync(new URL("./main_static_sha256.json", import.meta.url), "utf8"));
assert.equal(sha256(code), hashes[entry]);
const parsed = parseModule(code, acorn.parse, eslintScope);
const units = topLevelStatements(parsed.ast);
const scope = parsed.scopes.scopes.find((s) => s.type === "module");
// Trace the actual call through the named import and export to the defining
// cell. These are parser facts; they do not authorize dropping the provider's
// other units or replacing a live cell with a snapshot.
const [declaration] = units[5].node.declarations;
const call = declaration.init;
assert.equal(call.type, "CallExpression");
const alias = scope.set.get(call.callee.name);
assert(alias.references.some((r) => r.identifier === call.callee && r.isRead()));
const [imported] = alias.defs;
assert.equal(imported.type, "ImportBinding");
assert.equal(imported.parent.source.value, "./chunk-BLPUKQJE.js");
const providerName = path.basename(imported.parent.source.value);
const exported = imported.node.imported.name;
assert.deepEqual([declaration.id.name, alias.name, providerName, exported], ["po", "Ve", "chunk-BLPUKQJE.js", "b"]);
const providerPath = path.join(bundle, providerName);
const providerCode = readFileSync(providerPath, "utf8");
assert.equal(sha256(providerCode), hashes[providerName]);
const providerParse = parseModule(providerCode, acorn.parse, eslintScope);
const providerUnits = topLevelStatements(providerParse.ast);
const providerScope = providerParse.scopes.scopes.find((s) => s.type === "module");
const exportRow = providerParse.ast.body.find((node) => node.type === "ExportNamedDeclaration");
const exp = exportRow.specifiers.find((sp) => sp.exported.name === exported);
const factory = providerScope.set.get(exp.local.name);
assert.equal(factory.defs.length, 1);
assert.equal(factory.references.filter((r) => r.isWrite() && !r.init).length, 0);
const factoryDeclaration = factory.defs[0].node;
const factoryOrdinal = providerUnits.findIndex(({ node }) => node.declarations?.includes(factoryDeclaration));
assert.deepEqual([factory.name, factoryOrdinal], ["n", 7]);
const creator = factoryDeclaration.init;
assert.equal(creator.type, "ArrowFunctionExpression");
const loader = creator.body;
assert.equal(loader.type, "ArrowFunctionExpression");
const creatorScope = providerParse.scopes.acquire(creator);
assert.deepEqual(
  creatorScope.through.map((r) => r.identifier.name),
  []
);
const loaderScope = providerParse.scopes.acquire(loader);
const captures = [...new Set(loaderScope.through.map((r) => r.resolved))];
assert.deepEqual(captures.map((binding) => binding.name).sort(), ["a", "b"]);
assert(captures.every((binding) => binding.scope === creatorScope && binding.defs[0].type === "Parameter"));
const callbackScope = parsed.scopes.acquire(call.arguments[0]);
const callbackCaptures = [
  ...new Set(callbackScope.through.filter((r) => r.resolved).map((r) => r.resolved.name)),
].sort();
assert.deepEqual(callbackCaptures, []);
// Exercise the resolved export with synthetic observable callbacks. A later
// call publishes the cache before callback reentry, even if the callback throws.
const provider = await import("data:text/javascript," + encodeURIComponent(providerCode));
const makeWrapper = provider[exported];
const failure = new Error("callback failed after publishing exports");
let calls = 0;
let partial;
const reenter = makeWrapper((exports, module) => {
  calls++;
  partial = exports;
  assert.equal(module.exports, exports);
  exports.seen = true;
  assert.equal(reenter(), exports);
  throw failure;
});
assert.equal(calls, 0);
assert.throws(reenter, (error) => error === failure);
assert.equal(reenter(), partial);
assert.equal(partial.seen, true);
assert.equal(calls, 1);

// Contrast lazy creation with an eager call at the initializer.
function observe(movedFirst, eager) {
  let captured;
  let calls = 0;
  const arrow = () => 42;
  const make = () => {
    const load = makeWrapper((exports) => {
      calls++;
      exports.captured = captured;
    });
    assert.equal(calls, 0);
    if (eager) load();
    return load;
  };
  if (movedFirst) captured = arrow;
  const load = make();
  if (!movedFirst) captured = arrow;
  const exports = load();
  assert.equal(load(), exports);
  assert.equal(calls, 1);
  return exports.captured === arrow;
}
const wrapperControl = {
  lazy: [observe(false, false), observe(true, false)],
  eager: [observe(false, true), observe(true, true)],
};
assert.deepEqual(wrapperControl, { lazy: [true, true], eager: [false, true] });
const wrapperReport = {
  consumer: { owner: entry, ordinal: 5, binding: declaration.id.name, alias: alias.name, callbackCaptures },
  provider: {
    owner: providerName,
    sha256: hashes[providerName],
    ordinal: factoryOrdinal,
    binding: factory.name,
    exported,
    captures: captures.map((binding) => binding.name).sort(),
  },
  moved: { ordinal: 1337, from: entry, to: scroll },
  wrapperControl,
  reentry: { calls, retainedPartialExportsAfterThrow: true },
};
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "wrapper-boundary.json"),
  JSON.stringify(wrapperReport, null, 2)
);
console.log(JSON.stringify(wrapperReport));
