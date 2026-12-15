import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { runInNewContext } from "node:vm";

const deployment = { version: 1, profile: "standalone-ecmascript" };

function split(source, units, expected) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "builtins-"));
  const input = path.join(root, "entry.mjs");
  const out = path.join(root, "out");
  const config = path.join(root, "deployment.json");
  const log = path.join(root, "move.json");
  writeFileSync(input, source);
  writeFileSync(config, JSON.stringify(deployment));
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "tools.mjs", units }]));
  const result = spawnSync(process.env.OPERATIONS, ["--deployment", config, input, log, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expected ? 0 : 1, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  if (!expected) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
    return verdict;
  }
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(existsSync(path.join(out, "tools.mjs")));
  for (const file of [input, path.join(out, "entry.mjs")]) {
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
  assert.throws(
    () => runInNewContext(source.replace("export { values };", "")),
    (e) => e === "same constructor"
  );
  assert.equal(split(source, [0], null).reference.end, "threw");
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
  Object = replacement;
  if (Object !== replacement || ({}).constructor !== saved) throw "wrong binding";
  if (({}).constructor(replacement) !== replacement || new saved(replacement) !== replacement) throw "wrong result";
  class Child extends saved {}
  if (new Child(replacement).constructor !== Child) throw "lost new target";
  saved.prototype.constructor = replacement;
  if (({}).constructor !== replacement) throw "stale prototype";
`);
