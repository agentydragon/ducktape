import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { runInNewContext } from "node:vm";
import { certifyMove, stageMove, strictRefusal } from "../../check_move.mjs";

const toolsLeaf = { target: "tools.mjs", importOrder: [], imports: { "entry.mjs": ["tools.mjs"] } };

const deployment = { version: 1, profile: "standalone-ecmascript" };

function split(source, units, expected, expectedThrow) {
  const { entry, operation, out } = stageMove(source, units, toolsLeaf);
  const config = path.join(path.dirname(entry), "deployment.json");
  writeFileSync(config, JSON.stringify(deployment));
  const flags = ["--deployment", config];
  if (!expected) {
    const verdict = strictRefusal([...flags, entry, operation, out]);
    if (expectedThrow !== undefined) {
      assert.equal(verdict.reference.end, "threw", JSON.stringify(verdict));
      const observe = "try { await import(process.argv[1]); } catch (value) { console.log(JSON.stringify(value)); }";
      const actual = execFileSync(process.execPath, ["--input-type=module", "-e", observe, pathToFileURL(entry).href]);
      assert.deepEqual(JSON.parse(actual), expectedThrow);
    }
    return verdict;
  }
  const verdict = certifyMove(entry, operation, out, flags);
  assert.deepEqual(verdict.deployment, deployment);
  assert.ok(existsSync(path.join(out, "tools.mjs")));
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = "const api = await import(process.argv[1]); console.log(JSON.stringify(api.result));";
    const actual = execFileSync(process.execPath, ["--input-type=module", "-e", consumer, pathToFileURL(file).href]);
    assert.deepEqual(JSON.parse(actual), expected);
  }
}

split(
  `const names = ["north", "east"];
   const width = Math.max(names[0].length, names[1].length);
   const label = String.fromCharCode(65 + width);
   if (!Array.isArray(names) || width !== 5 || label !== "F") throw "wrong shape";
   export const result = [names, width, label];`,
  [0, 1, 2],
  [["north", "east"], 5, "F"]
);

// Run both branches in fresh realms: a wrong read must neither admit a
// throwing module nor prevent the matching normal split from executing.
function checkObservation(builtin, setup, observation) {
  const source = `const saved = ${builtin};
    ${setup}
    const observed = ${observation};`;
  split(`${source} if (observed) throw "marked"; export { saved };`, [0], null, "marked");
  split(`${source} if (!observed) throw "marked"; export const result = [observed];`, [0], [true]);
}

// EvaluateCall and EvaluateNew get the callee before ArgumentListEvaluation.
// The replacement affects only the fresh lookup. Exercise direct calls,
// property references and construction through the same observation.
for (const [name, method, argument, replacement, expected] of [
  ["String", "", "7", "() => 99", '"7"'],
  ["Math", ".max", "4", "{ max: () => 99 }", "4"],
  ["Array", ".isArray", "[]", "{ isArray: () => 99 }", "true"],
]) {
  checkObservation(
    name,
    `const during = ${name}${method}((${name} = ${replacement}, ${argument}));
     const fresh = ${name}${method}(${argument});
     const original = saved${method}(${argument});
     ${name} = saved;`,
    `during === ${expected} && fresh === 99 && original === ${expected}`
  );
}

// A lookup one step later gets a different function. Matching length
// alone would miss that the replacement returns an ordinary object.
for (const invoke of ["", "new "]) {
  checkObservation(
    "Array",
    `function replacement() { return { length: 1 }; }
     const during = ${invoke}Array((Array = replacement, 1));
     const fresh = ${invoke}Array(1);
     const original = ${invoke}saved(1);
     Array = saved;`,
    `during.length === 1 && fresh.length === 1 && saved.isArray(during) &&
     !saved.isArray(fresh) && saved.isArray(original)`
  );
}

for (const name of ["Uint8Array", "Uint16Array", "Int32Array", "Uint32Array"]) {
  checkObservation(
    name,
    `const during = new ${name}((${name} = Array, 1));
     const fresh = new ${name}(1);
     const original = new saved(1);
     ${name} = saved;`,
    "during.constructor === saved && fresh.constructor === Array && original.constructor === saved"
  );
}

for (const [setup, observation] of [
  ["", '"abc".toLocaleUpperCase === saved.prototype.toLocaleUpperCase'],
  ['String = Uint16Array; saved.prototype.marker = 7; const read = "".marker; String = saved;', "read === 7"],
  ["saved.prototype.constructor = 7;", '"".constructor === 7'],
  ["saved.prototype.endsWith = () => false;", '!"abc".endsWith("c")'],
  ["saved.prototype.slice = function () { return this; };", '"abc".slice() === "abc"'],
  ["delete saved.prototype.slice;", '"abc".slice === undefined'],
  ['saved.prototype.part = saved.prototype.substring; saved.prototype.substring = () => "";', '"abc".part(1) === "bc"'],
  ["saved.prototype[0] = 7; saved.prototype[5] = 8;", '"a"[0] === "a" && "a"[5] === 8 && "a".length === 1'],
]) {
  checkObservation("String", setup, observation);
}

// The ambient profile still represents String as a host handle. Until that
// identity is shared, a primitive cannot expose the original heap constructor.
const inherited = `const saved = String;
  const alias = "".constructor;
  if (alias === saved) throw "same String";
  export { saved };`;
await assert.rejects(
  import(`data:text/javascript,${encodeURIComponent(inherited)}`),
  (value) => value === "same String"
);
const unresolved = split(inherited, [0], null);
assert.equal(unresolved.reference.end, "stopped");
assert.match(unresolved.reference.reason, /primitive String constructor identity/);

// A lexical parameter must neither read nor replace the ambient binding.
split(
  `const pi = Math.PI;
   function local(Math) { Math = Math + 1; return Math; }
   const shadow = local(41);
   if (shadow !== 42 || pi !== 3.141592653589793 || Math.PI !== pi) throw "shadow";
   export const result = [pi, shadow];`,
  [0],
  [Math.PI, 42]
);

// Reading the replacement before the assignment would change both the
// constructor identity and the result. Restore it before consumer code runs.
const replaced = `const saved = Array;
  function fake() { return false; }
  Array = { isArray: fake };
  const fresh = Array;
  const original = saved.isArray([]);
  const changed = fresh.isArray([]);
  Array = saved;
  if (saved !== Array || saved === fresh || !original || changed || typeof Array !== "function") throw "stale";
  export const result = [original, changed];`;
split(replaced, [0], [true, false]);
const refusal = split(replaced, [0, 3], null);
assert.ok(refusal.refusal.scheduleFailure.crossedUnits.some((unit) => unit.id === 2));

for (const array of ["[]", "Array()", "[1,2].slice(1)", "new Array(3)"]) {
  const source = `const saved = Array; const values = ${array};
    if (values.constructor === saved) throw "same constructor";
    export { values };`;
  split(source, [0], null, "same constructor");
}

split(
  `const saved = Array;
   const values = new saved(3);
   Array = () => 1;
   if (values.constructor !== saved || [].constructor === Array || Array() !== 1) throw "stale";
   saved.prototype.constructor = Array;
   if (values.constructor !== Array) throw "stale prototype";
   saved.prototype.constructor = saved;
   Array = saved;
   export const result = [values.length, [].constructor === Array];`,
  [0],
  [3, true]
);

// A write to a static method on the host constructor must not leave the
// original method visible to a saved alias.
const changeStatic = `const saved = Array; Array.isArray = () => false;
  if (saved.isArray([])) throw "stale method";`;
runInNewContext(changeStatic);
assert.equal(split(changeStatic, [0], null).reference.end, "stopped");

// Reaching an unsupported host binding still prevents publication.
const stopped = split("const first = Math.PI; const outside = globalThis; export { first };", [0], null);
assert.equal(stopped.reference.end, "stopped");
assert.match(stopped.reason, /globalThis/);

// A lexical Object can supply its own method. Its name grants no intrinsic behavior.
split(
  `function apply(Object) { return Object.defineProperties(2); }
   const answer = apply({ defineProperties(value) { return value + 1; } });
   if (answer !== 3) throw "wrong method";
   export const result = [answer];`,
  [0],
  [3]
);

// Enabling the heap constructor alone would miss this throw because the
// inherited constructor still uses a host identity.
const same = `const saved = Object;
  if (({}).constructor === saved) throw "same constructor";
  export const result = false;`;
await assert.rejects(
  import(`data:text/javascript,${encodeURIComponent(same)}`),
  (error) => error === "same constructor"
);
const gated = split(same, [0], null);
assert.equal(gated.reference.end, "stopped");
assert.deepEqual(gated.reference.unansweredHostRef, { kind: "binding", name: "Object" });

// Only the explicit write to the prototype redirects inherited reads.
runInNewContext(`
  const saved = Object;
  const replacement = {};
  const input = {};
  if (new Object(input, Object = replacement) !== input) throw "re-read global";
  if (Object !== replacement || ({}).constructor !== saved) throw "wrong binding";
  if (({}).constructor(replacement) !== replacement || new saved(replacement) !== replacement) throw "wrong result";
  const alias = new saved(input);
  alias.key = 7;
  if (input.key !== 7) throw "lost alias";
  class Child extends saved {}
  const child = new Child(input);
  if (child.constructor !== Child) throw "lost new target";
  child.key = 8;
  if (input.key !== 7) throw "derived alias";
  const first = new saved();
  first.key = true;
  if (first.constructor !== saved || new saved(null).key !== undefined ||
      new saved(undefined).constructor !== saved) throw "wrong allocation";
  if (new saved(1).valueOf() !== 1) throw "wrong boxing";
  saved.prototype.constructor = replacement;
  if (({}).constructor !== replacement) throw "stale prototype";
`);

const convert = `const saved = String;
  const text = String(42);
  String = () => "changed";
  const current = String(42);
  const original = saved(false);
  String = saved;
  if (text !== "42" || current !== "changed" || original !== "false") throw "wrong conversion";
  export const result = [text, current, original, saved(), saved(undefined)];`;
split(convert, [0], ["42", "changed", "false", "", "undefined"]);

// Replacing the method must affect both string and RegExp searches, even
// after a successful call through the original method.
split(
  `const saved = String.prototype.replace;
   const first = "ab".replace("a", "x");
   String.prototype.replace = () => "override";
   const plain = "ab".replace("a", "x");
   const regex = "ab".replace(/ab/g, "y");
   String.prototype.replace = saved;
   const last = "ab".replace(/ab/g, "y");
   if (first !== "xb" || plain !== "override" || regex !== "override" || last !== "y") throw "stale method";
   export const result = [first, plain, regex, last];`,
  [0],
  ["xb", "override", "override", "y"]
);

for (const [expression, native, reason] of [
  [
    "new String(42)",
    'typeof result === "object" && result.valueOf() === "42"',
    /unimplemented host constructor String/,
  ],
  ["String({})", 'result === "[object Object]"', /object is converted to a primitive/],
]) {
  const source = `const first = 1; export const result = ${expression};`;
  execFileSync(process.execPath, ["--input-type=module", "-e", `${source} if (!(${native})) throw "wrong result";`]);
  const declined = split(source, [0], null);
  assert.equal(declined.reference.end, "stopped");
  assert.match(declined.reference.reason, reason);
}
