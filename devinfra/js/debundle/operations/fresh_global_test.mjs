import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { createContext, runInNewContext, SourceTextModule } from "node:vm";

const fresh = ["--reference-fresh-global", "__cache"];

function check(body, flags, reason) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "fresh-"));
  const input = path.join(dir, "main.mjs");
  const moves = path.join(dir, "moves.json");
  const out = path.join(dir, "out");
  writeFileSync(input, "const seed = 4;\n" + body + "\nexport { seed };");
  writeFileSync(
    moves,
    JSON.stringify([
      { source: "main.mjs", target: "seed.mjs", units: [0], importOrder: [], imports: { "main.mjs": ["seed.mjs"] } },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, [...flags, input, moves, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, reason ? 1 : 0, run.stdout + run.stderr);
  const result = JSON.parse(run.stdout);
  if (reason) {
    assert.equal(result.status, "rejected");
    assert.match(result.reason, reason);
    assert.equal(result.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  } else {
    const keys = flags.filter((_, i) => flags[i - 1] === "--reference-fresh-global");
    assert.deepEqual(result.referenceFreshGlobals, keys.length ? keys : undefined);
    const absent = flags.filter((_, i) => flags[i - 1] === "--reference-absent-global");
    assert.deepEqual(result.referenceAbsentGlobals, absent.length ? absent : undefined);
    assert.equal(result.reference.end, "normal");
    assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
    const permitted = flags.includes("--reference-string-compilation");
    assert.equal(result.referenceStringCompilation, permitted ? true : undefined);
    return out;
  }
}

test("an initially missing property retains a live object and can be overwritten", () => {
  const body = `
    const root = globalThis;
    if ("__cache" in root || root.__cache !== undefined) throw 1;
    if (!root.__cache) root.__cache = { n: seed };
    const saved = root.__cache;
    saved.n++;
    if (globalThis.__cache.n !== 5 || saved !== globalThis.__cache) throw 2;
    if ("__other" in root) throw 3;
    root.__other = saved;
    root.__cache = undefined;
    if (!("__cache" in root) || root.__cache !== undefined || root.__other !== saved) throw 4;
    root.__cache = { n: 7 };
    if (root.__cache === saved || saved.n !== 5) throw 5;
  `;
  runInNewContext(body, { seed: 4 });
  check(body, [...fresh, "--reference-fresh-global", "__other"]);
  check(body, [], /globalThis/);
  check(body, fresh, /__other/);
});

test("a fresh slot grants no other globals or dynamic compilation", () => {
  const existing = 'if (typeof globalThis.JSON !== "object") throw 1;';
  runInNewContext(existing);
  check(existing, fresh, /globalThis\.JSON/);
  for (const name of ["JSON", "process", "globalThis", "__proto__", "__defineGetter__"]) {
    check(existing, ["--reference-fresh-global", name], /private fresh global/);
  }
  check(existing, [...fresh, "--host-promise", "typeof-undefined:__cache"], /isolated reference/);
  check('Function("return true")();', [...fresh, "--host-promise", "ecmascript"], /Function/);
});

test("an inherited setter can observe the attempted initialization", () => {
  const body = `
    Object.defineProperty(Object.prototype, "__cache", { set(v) { throw 7; } });
    globalThis.__cache = {};
  `;
  assert.throws(
    () => runInNewContext(body),
    (e) => e === 7
  );
  check(body, [...fresh, "--host-promise", "ecmascript"], /prototype|promise/);
});

test("an absent bare name differs from an own undefined property", () => {
  const absent = "void __cache;";
  assert.throws(() => runInNewContext(absent), { name: "ReferenceError" });
  check(absent, fresh, /__cache/);
  const body = `
    if (typeof __cache !== "undefined" || "__cache" in globalThis) throw 1;
    globalThis.__cache = seed;
    if (typeof __cache !== "number" || __cache !== seed) throw 2;
    globalThis.__cache = undefined;
    if (!("__cache" in globalThis) || __cache !== undefined) throw 3;
    globalThis.__cache = {};
    if (typeof __cache !== "object") throw 4;
  `;
  runInNewContext(body, { seed: 4 });
  check(body, fresh);
  for (const value of ["{}", "false", "null", '"text"', "() => 1"]) {
    const read = `globalThis.__cache = ${value}; if (__cache !== globalThis.__cache) throw 1;`;
    runInNewContext(read);
    check(read, fresh, /__cache/);
  }
});

test("a handed function preserves identity, call receiver and current typeof", () => {
  const body = `
    function read() { "use strict"; return this; }
    globalThis.__cache = read;
    const detached = globalThis.__cache;
    if (typeof __cache !== "function" || detached !== read) throw 1;
    if (globalThis.__cache() !== globalThis || detached() !== undefined) throw 2;
    globalThis.__cache = false;
    if (typeof __cache !== "boolean" || detached !== read) throw 3;
  `;
  runInNewContext(body);
  check(body, fresh);
});

test("a selected property gives no evidence about unknown names or global prototype changes", () => {
  for (const body of [
    'if (typeof __other !== "undefined") throw 1;',
    'if ("__other" in globalThis) throw 1;',
    "if (globalThis.__other !== undefined) throw 1;",
  ]) {
    runInNewContext(body);
    check(body, fresh, /__other/);
  }
  const change = "Object.setPrototypeOf(globalThis, { __cache: 9 }); if (globalThis.__cache !== 9) throw 1;";
  runInNewContext(change);
  check(change, [...fresh, "--host-promise", "ecmascript"], /prototype|setPrototypeOf|host/i);
});

const absent = ["--reference-absent-global", "navigator"];

test("only the selected host name is missing in the isolated reference realm", () => {
  const body = `
    if (typeof navigator !== "undefined" || "navigator" in globalThis) throw 1;
    if (globalThis.navigator !== undefined) throw 2;
    globalThis.__cache = () => 6;
    if (typeof __cache !== "function" || globalThis.__cache() !== 6) throw 3;
    if (typeof navigator !== "undefined") throw 4;
  `;
  runInNewContext(body);
  check(body, [...fresh, ...absent]);
  check(body, fresh, /typeof navigator/);
  check(body, [...fresh, "--reference-absent-global", "document"], /typeof navigator/);
  assert.throws(() => runInNewContext("void navigator;"), { name: "ReferenceError" });
  check("void navigator;", absent, /host reference navigator/);
  for (const key of ["JSON", "globalThis", "__cache", "toString", "anotherName", "__example-store__"]) {
    check(body, [...fresh, "--reference-absent-global", key], /optional host global/);
  }
  check(body, [...absent, "--reference-fresh-global", "navigator"], /private fresh global/);
  check(body, [...absent, "--host-promise", "typeof-undefined:navigator"], /isolated reference/);
});

test("writes cannot hide behind an absent host observation", () => {
  for (const value of ["undefined", "0", "{}", "() => 7"]) {
    const body = `const root = globalThis; root.navigator = ${value}; if (!("navigator" in root)) throw 1;`;
    runInNewContext(body);
    check(body, absent, /property of host value globalThis/);
  }
  const bare = '"use strict"; navigator = 1;';
  assert.throws(() => runInNewContext(bare), { name: "ReferenceError" });
  // Assigning to an unresolved identifier is opaque to the evaluator.
  check(bare, absent, /opaque code/);
  const define = 'Object.defineProperty(globalThis, "navigator", { value: 1 }); if (navigator !== 1) throw 1;';
  runInNewContext(define);
  check(define, [...absent, "--host-promise", "ecmascript"], /host|defineProperty|object/i);
  const inherited = 'Object.prototype.navigator = 1; if (typeof navigator !== "number") throw 1;';
  runInNewContext(inherited);
  check(inherited, [...absent, "--host-promise", "ecmascript"], /absent global prototype/);
});

const isolated = ["--host-promise", "ecmascript", "--host-promise", "ecmascript-global"];
const permission = "--reference-string-compilation";

test("explicitly absent realm aliases and private registry on a recovered global", async () => {
  const flags = [
    ...isolated,
    permission,
    ...["self", "global", "__core-js_shared__"].flatMap((key) => ["--reference-absent-global", key]),
  ];
  const root = 'const root = Function("return this")();';
  const body =
    root +
    `
    if (typeof self !== "undefined" || typeof global !== "undefined") throw 1;
    if ("__core-js_shared__" in root || root["__core-js_shared__"] !== undefined) throw 2;
  `;
  runInNewContext(body);
  const out = check(body, flags);
  const context = createContext({});
  const load = (file) => new SourceTextModule(readFileSync(path.join(out, file), "utf8"), { context });
  const entry = load("main.mjs");
  await entry.link((specifier) => {
    assert.equal(specifier, "./seed.mjs");
    return load(specifier);
  });
  await entry.evaluate();
  assert.equal(entry.namespace.seed, 4);
  check(body, flags.slice(0, -2), /host|property/i);
  check(root + 'root["__core-js_shared__"] = 1;', flags, /host|property/i);
  check('Object.prototype["__core-js_shared__"] = 1;', flags, /absent global prototype/);
  check("void self;", flags, /host reference self/);
});

test("a closed function sees the same live global slots only with explicit compilation permission", () => {
  const flags = [...isolated, ...fresh, ...absent];
  const body = `
    const make = globalThis.Function;
    const root = new make("return this")();
    if (root !== globalThis || root.Function !== Function || root.Object !== Object) throw 1;
    if ("navigator" in root || root.__cache !== undefined) throw 2;
    root.__cache = { value: seed };
    if (globalThis.__cache.value !== seed || typeof __cache !== "object") throw 3;
    globalThis.__cache = () => 7;
    if (root.__cache() !== 7 || typeof __cache !== "function") throw 4;
    if (new make("")() !== undefined) throw 5;
  `;
  const native = (strings) => runInNewContext(body, { seed: 4 }, { contextCodeGeneration: { strings } });
  native(true);
  assert.throws(() => native(false), { name: "EvalError" });
  check(body, flags, /unimplemented host constructor %Function%/);
  check(body, [...flags, permission]);
  check(body, [...fresh, permission, ...isolated.slice(0, 2)], /isolated reference/);
  check(body, [...fresh, permission, ...isolated.slice(2)], /isolated reference/);
});

test("permission cannot authorize writes through a compiled alias or conflicting host observations", () => {
  const flags = [...isolated, permission, ...fresh, ...absent];
  for (const key of ["Function", "navigator"]) {
    const body = `const root = Function("return this")(); root.${key} = () => 7; if (root.${key}() !== 7) throw 1;`;
    runInNewContext(body);
    check(body, flags, /property of host value globalThis/);
  }
  for (const promise of [
    "typeof-undefined:__cache",
    "global-property-undefined:__cache",
    "global-property-undefined:navigator",
  ]) {
    check("globalThis.__cache = seed;", [...flags, "--host-promise", promise], /isolated reference/);
  }
});

test("strict startup refuses transient inheritance through the VM global prototype", () => {
  // The VM has a mutable object between globalThis and Object.prototype.
  // Looking only before and after startup misses both changes.
  const read = `
    const parent = Object.getPrototypeOf(globalThis);
    parent.__cache = 7;
    parent.navigator = true;
    const value = globalThis.__cache;
    const tag = typeof navigator;
    delete parent.__cache;
    delete parent.navigator;
    if ("__cache" in globalThis || "navigator" in globalThis) throw 1;
    if (value === 7 && tag === "boolean") throw 2;
  `;
  const write = `
    const root = Function("return this")();
    const getParent = Object.getPrototypeOf;
    const parent = getParent(root);
    let observed;
    Object.defineProperty(parent, "__cache", {
      configurable: true, set(value) { observed = value; }
    });
    globalThis.__cache = 7;
    delete globalThis.__cache;
    delete parent.__cache;
    if ("__cache" in globalThis) throw 1;
    if (observed === 7) throw 2;
  `;
  for (const [body, flags] of [
    [read, [...fresh, ...absent, "--host-promise", "ecmascript"]],
    [write, [...fresh, ...isolated, permission]],
  ]) {
    assert.throws(
      () => runInNewContext('"use strict";' + body),
      (e) => e === 2
    );
    check(body, flags, /prototype of a primitive or a host value/);
  }
});
