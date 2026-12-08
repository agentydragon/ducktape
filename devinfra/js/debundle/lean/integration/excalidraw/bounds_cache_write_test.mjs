import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { acorn } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";

const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
const tmp = process.env.TEST_TMPDIR;
const editor = readFileSync(path.join(bundle, "chunk-PN7KOLDJ.js"), "utf8");
const units = topLevelStatements(parseModule(editor, acorn.parse).ast);
const [ctor, field, alias] = units.slice(1247, 1250).map(({ node }) => node);
const [receiver, key, value] = field.expression.arguments;
assert.equal(ctor.declarations[0].init.type, "ClassExpression");
assert.equal(ctor.declarations[0].id.name, receiver.name);
assert.equal(key.value, "boundsCache");
assert.equal(value.callee.name, "WeakMap");
assert.equal(alias.declarations[0].init.name, receiver.name);
const helper = units.find(({ node }) => node.specifiers?.some((sp) => sp.local.name === field.expression.callee.name));
const runtime = helper.node.source.value;
copyFileSync(path.join(bundle, runtime), path.join(tmp, runtime));
for (const node of parseModule(readFileSync(path.join(bundle, runtime), "utf8"), acorn.parse).ast.body) {
  if (node.type === "ImportDeclaration")
    copyFileSync(path.join(bundle, node.source.value), path.join(tmp, node.source.value));
}
writeFileSync(path.join(tmp, "package.json"), '{"type":"module"}');

const declarator = (node) => {
  const { start, end } = node.declarations[0];
  return `${node.kind} ${editor.slice(start, end)};`;
};
const entry = path.join(tmp, "entry.mjs");
const before = `console.log("own before", Object.hasOwn(${receiver.name}, "boundsCache"));`;
const write = editor.slice(field.start, field.end);
const check = `const desc = Object.getOwnPropertyDescriptor(${alias.declarations[0].id.name}, "boundsCache");
console.log("own after", desc.value instanceof WeakMap, desc.writable, desc.enumerable, desc.configurable);`;
const program = (middle) =>
  [editor.slice(helper.start, helper.end), declarator(ctor), ...middle, declarator(alias), check].join("\n");
writeFileSync(entry, program([before, write]));

function split(name, ordinals) {
  const operations = path.join(tmp, name + ".json");
  const out = path.join(tmp, name);
  writeFileSync(
    operations,
    JSON.stringify([
      { source: "entry.mjs", target: "cache.mjs", units: ordinals, importOrder: [path.basename(runtime)] },
    ])
  );
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", entry, operations, out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  return { run, out, verdict: JSON.parse(run.stdout) };
}

const ordered = split("ordered", [1, 2, 3, 4]);
assert.equal(ordered.run.status, 0, ordered.run.stdout + ordered.run.stderr);
const emitted = path.join(ordered.out, "entry.mjs");
const observed = { output: "own before false\nown after true true true true\n", exports: {} };
assert.deepEqual(observeModule(entry), observed);
assert.deepEqual(observeModule(emitted), observed);

const advanced = split("advanced", [1, 3, 4]);
assert.equal(advanced.run.status, 1, advanced.run.stdout + advanced.run.stderr);
assert.ok(advanced.verdict.refusal.scheduleFailure, advanced.run.stdout);
assert.equal(existsSync(advanced.out), false);
const reordered = path.join(tmp, "reordered.mjs");
writeFileSync(reordered, program([write, before]));
assert.deepEqual(observeModule(reordered), { output: "own before true\nown after true true true true\n", exports: {} });

// An inherited key selects the captured native defineProperty. Its descriptor
// is an ordinary object, so ToPropertyDescriptor also reads an inherited get.
const host = path.join(tmp, "host.mjs");
writeFileSync(
  host,
  `
Object.defineProperty(Function.prototype, "boundsCache", {configurable: true, value: 0});
Object.defineProperty(Object.prototype, "get", {
  __proto__: null, configurable: true,
  get() {
    if (Object.hasOwn(this, "value") && this.value instanceof WeakMap) {
      delete Object.prototype.get;
      throw new RangeError("descriptor getter");
    }
    return undefined;
  }
});`
);
const failed = { output: "own before false\n", error: "RangeError" };
assert.deepEqual(observeModule(entry, host), failed);
assert.deepEqual(observeModule(emitted, host), failed);
assert.deepEqual(observeModule(reordered, host), { output: "", error: "RangeError" });

// The write can cross a retained declaration whose cell it cannot observe.
// Check both a normal completion and the throw in the same linked layout.
writeFileSync(entry, program(['const marker = "retained";', write]) + "\nconsole.log(marker);");
const independent = split("independent", [1, 3, 4]);
assert.equal(independent.run.status, 0, independent.run.stdout + independent.run.stderr);
const independentEntry = path.join(independent.out, "entry.mjs");
const afterMarker = { output: "own after true true true true\nretained\n", exports: {} };
assert.deepEqual(observeModule(entry), afterMarker);
assert.deepEqual(observeModule(independentEntry), afterMarker);
assert.deepEqual(observeModule(entry, host), { output: "", error: "RangeError" });
assert.deepEqual(observeModule(independentEntry, host), { output: "", error: "RangeError" });

// Exercise the production stand-in and the live imported function in CoreJS.
// The shim can stop execution between the defineProperty read and the exported arrow.
const evaluateHelper = (mode, init, frontend = "native") => {
  writeFileSync(
    path.join(tmp, "field.mjs"),
    `import { d as field } from "${runtime}";
var receiver = ${init};
if (field(receiver, "boundsCache", 42) !== 42 || receiver.boundsCache !== 42) throw "wrong field or result";`
  );
  const run = spawnSync(process.env.FIELD_HELPER_TEST, [tmp, path.basename(runtime), mode], {
    encoding: "utf8",
    env: {
      ...process.env,
      DEBUNDLE_LEAN_STAND_IN_FRONTEND: frontend,
      DEBUNDLE_LEAN_MODULE_IO: path.resolve(process.env.MODULE_IO),
    },
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
};
evaluateHelper("absent", "{}");
evaluateHelper("absent", "{}", "acorn");
evaluateHelper("present", "{__proto__: {boundsCache: 0}}");
evaluateHelper("shim", "{}");
const fieldFile = path.join(tmp, "field.mjs");
function checkField(mode) {
  const frame = spawnSync(process.env.FIELD_HELPER_TEST, [tmp, path.basename(runtime), mode], { encoding: "utf8" });
  assert.ifError(frame.error);
  assert.equal(frame.status, 0, frame.stdout + frame.stderr);
}

writeFileSync(
  fieldFile,
  [editor.slice(helper.start, helper.end), declarator(ctor), write, declarator(alias)].join("\n")
);
checkField("pinned-alias");

// Move only the class and its alias into the owner. The field call stays in
// the entry module and must preserve the same descriptor and thrown effects.
writeFileSync(entry, program([write]));
const retainedField = split("retained-field", [1, 3]);
assert.equal(retainedField.run.status, 0, retainedField.run.stdout + retainedField.run.stderr);
const retainedEntry = path.join(retainedField.out, "entry.mjs");
assert.deepEqual(observeModule(retainedEntry), observeModule(entry));
assert.deepEqual(observeModule(retainedEntry, host), observeModule(entry, host));

// Execute a callback that mutates the class, or reassigns its outer cell.
// Only the latter can change the value copied by an intervening alias.
const callbackHost = path.join(tmp, "callback-host.mjs");
writeFileSync(
  callbackHost,
  `const define = Object.defineProperty;
define(Function.prototype, "boundsCache", { value: 0, configurable: true });
Object.defineProperty = function (target, key, descriptor) {
  if (key === "boundsCache" && descriptor.value instanceof WeakMap) target.update();
  return define(target, key, descriptor);
};`
);
for (const [mode, update] of [
  ["alias", "Local.updated = true"],
  ["alias-callback", "C = class Replacement {}"],
  ["alias-tail", "Local.updated = true"],
]) {
  const header = `import { d as field } from "${runtime}";
var C = class Local { static update() { ${update} } };`;
  const value = mode === "alias-tail" ? "(C = class Replacement {}, new WeakMap())" : "new WeakMap()";
  const set = `field(C, "boundsCache", ${value});`;
  const alias = "var Alias = C;";
  const inspect = 'console.log("same", Alias === C);';
  writeFileSync(fieldFile, [header, set, alias, inspect].join("\n"));
  checkField(mode);
  writeFileSync(entry, [header, set, alias, inspect].join("\n"));
  const candidate = split(mode, [1, 3]);
  assert.equal(candidate.run.status, mode === "alias" ? 0 : 1, candidate.run.stdout + candidate.run.stderr);
  if (mode === "alias") {
    assert.deepEqual(
      observeModule(path.join(candidate.out, "entry.mjs"), callbackHost),
      observeModule(entry, callbackHost)
    );
  } else if (mode === "alias-callback") {
    assert.ok(candidate.verdict.refusal.scheduleFailure, candidate.run.stdout);
  } else {
    assert.match(candidate.verdict.reason, /assignment to imported binding C/);
  }
  assert.deepEqual(observeModule(fieldFile, callbackHost), { output: "same true\n", exports: {} });
  writeFileSync(fieldFile, [header, alias, set, inspect].join("\n"));
  assert.deepEqual(observeModule(fieldFile, callbackHost), {
    output: mode === "alias" ? "same true\n" : "same false\n",
    exports: {},
  });
}
// The captured writer receives the class when the key is inherited. An early
// call to its actual calculateBounds method first calls the coordinate helper.
// Initializing that helper early lets the freedraw predicate read element.type.
function boundsCallbackHost(name, element) {
  const preload = path.join(tmp, name + ".mjs");
  writeFileSync(
    preload,
    `const define = Object.defineProperty;
define(Function.prototype, "boundsCache", { value: 0, configurable: true });
Object.defineProperty = function (target, key, descriptor) {
  if (key === "boundsCache" && descriptor.value instanceof WeakMap) {
    target.calculateBounds(${element}, null);
  }
  return define(target, key, descriptor);
};`
  );
  return preload;
}
const boundsHost = boundsCallbackHost("early-type", '{ get type() { throw new RangeError("early type read"); } }');
const coords = declarator(units[1250].node);
const fromPoints = declarator(units[1257].node);
const prefix = [editor.slice(helper.start, helper.end), ...[616, 617, 1247].map((i) => declarator(units[i].node))];
function observeBoundsWindow(middle, preload = boundsHost) {
  writeFileSync(entry, [...prefix, ...middle].join("\n"));
  return observeModule(entry, preload);
}
const beforeCoordinates = { output: "", error: "TypeError" };
assert.deepEqual(observeBoundsWindow([write, coords, fromPoints]), beforeCoordinates);
writeFileSync(fieldFile, readFileSync(entry));
checkField("bounds-guard");
// Arguments are evaluated even when the callee is undefined.
const changedArgument = readFileSync(fieldFile, "utf8").replace("=Q(t,a)", "=Q(t.type,a)");
assert.notEqual(changedArgument, readFileSync(fieldFile, "utf8"));
writeFileSync(fieldFile, changedArgument);
assert.deepEqual(observeModule(fieldFile, boundsHost), { output: "", error: "RangeError" });
checkField("bounds-getter");
const earlyCoords = split("early-coordinates", [1, 2, 3, 5, 6]);
assert.equal(earlyCoords.run.status, 1, earlyCoords.run.stdout + earlyCoords.run.stderr);
assert.ok(earlyCoords.verdict.refusal.scheduleFailure, earlyCoords.run.stdout);
assert.equal(existsSync(earlyCoords.out), false);
assert.deepEqual(observeBoundsWindow([fromPoints, write, coords]), beforeCoordinates);
assert.deepEqual(observeBoundsWindow([coords, fromPoints, write]), { output: "", error: "RangeError" });

// With both coordinate helpers already live, calculateBounds reaches the
// point helper on a freedraw element. Its for-of can read the iterator.
const freedrawHost = boundsCallbackHost(
  "early-iteration",
  '{ type: "freedraw", points: { get [Symbol.iterator]() { throw new RangeError("early iteration"); } } }'
);
const freedrawCoords = declarator(units[1258].node);
assert.deepEqual(observeBoundsWindow([coords, freedrawCoords, write, fromPoints], freedrawHost), beforeCoordinates);
assert.deepEqual(observeBoundsWindow([coords, freedrawCoords, fromPoints, write], freedrawHost), {
  output: "",
  error: "RangeError",
});

const runtimePath = path.join(tmp, runtime);
const runtimeText = readFileSync(runtimePath, "utf8");
// A matching writer with a different assigned value must run its own body.
const changedValue = runtimeText.replace(":e[r]=o,", ":e[r]=0,");
assert.notEqual(changedValue, runtimeText);
writeFileSync(runtimePath, changedValue);
evaluateHelper("different-value", "{}");
const interposed = runtimeText.replace("r in e?t(e,r,", "r in e?o(e,r,");
assert.notEqual(interposed, runtimeText);
writeFileSync(runtimePath, interposed);
evaluateHelper("near-miss", "{}");
