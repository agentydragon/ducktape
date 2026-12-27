import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";
import { debundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

const nodeErrors = ["--reference-error-realm", "node"];

function sourceString(value) {
  return `String.fromCharCode(${Array.from({ length: value.length }, (_, index) => value.charCodeAt(index)).join(",")})`;
}

function run(text, status, extraFlags = nodeErrors) {
  const spec = stageSpec(text, [binding("a")], { owner: "value", host: { builtins: ["ecmascript"] } });
  const { entry, out } = spec;
  const verdict = debundle(specArgs(spec, extraFlags), status);
  assert.equal(verdict.mode, "certified_startup");
  if (status !== 0) assert.equal(verdict.certificateStartup, undefined);
  return { verdict, entry: pathToFileURL(entry), emitted: pathToFileURL(path.join(out, "entry.mjs")) };
}

async function certified(body, expected, extraFlags) {
  const { verdict, entry, emitted } = run("const a = 2; " + body, 0, extraFlags);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.certificateStartup, { world: "reference", end: "normal", candidateCertifiedNormal: true });
  for (const url of [entry, emitted]) assert.deepEqual({ ...(await import(url)) }, expected);
}

test("primitive replace matches once by UTF-16 unit and expands string substitutions", async () => {
  const cases = [
    ["hello", "h", "y"],
    ["ababa", "aba", "X"],
    ["same", "none", "new"],
    ["", "", "first"],
    ["abc", "", "$&-$'"],
    ["abc", "b", "$`|$&|$'|$$|$1|$<tag>|$$&|$"],
    ["a🌱b", "\ud83c", "x"],
    ["a🌱b", "\udf31", ""],
    ["😀", "😀", "\udfff"],
  ];
  const statements = cases.map(([text, search, replacement], i) => {
    const expected = text.replace(search, replacement);
    return `if (${sourceString(text)}.replace(${sourceString(search)}, ${sourceString(replacement)}) !== ${sourceString(expected)}) throw ${i};`;
  });
  await certified(
    statements.join("\n") + 'export const result = "hello".replace("h", "y"); export { a };',
    { result: "yello", a: 2 },
    []
  );
});

test("primitive replace declines callbacks and coercion", () => {
  for (const body of [
    '"abc".replace({ [Symbol.replace]() { return "hook"; } }, "x");',
    '"abc".replace("a", () => "x");',
    '"abc".replace("a", { toString() { return "x"; } });',
  ]) {
    const { verdict } = run(`const a = 2; ${body} export { a };`, 1, []);
    assert.equal(verdict.reference.end, "stopped");
  }
});

test("primitive replacement checks the inherited hook before the search bound", () => {
  const search = `"${"a".repeat(1024)}".replace("${"b".repeat(1024)}", "x");`;
  const check = (body) => run(`const a = 2; ${body} export { a };`, 1, []).verdict;
  const limited = check(search);
  assert.equal(limited.startupBlocker, "resource_limit");
  assert.deepEqual(limited.reference.resource, {
    operation: "string_replace_search",
    limit: 1048576,
    requested: 1025 * 1025,
  });
  const hooked = check('Object.prototype[Symbol.replace] = function () { return "hook"; };' + search);
  assert.equal(hooked.startupBlocker, "missing_semantics");
  assert.equal(hooked.reference.cause, "model");
  assert.equal(hooked.reference.resource, undefined);
  assert.match(hooked.reference.reason, /Symbol.replace/);
});

test("a real alias converts exact primitives and distinguishes absent from undefined", async () => {
  await certified(
    `
    const convert = String;
    if (typeof convert !== "function" || convert !== String) throw 1;
    if (convert() !== "" || convert(undefined) !== "undefined") throw 2;
    if (convert(-0) !== "0" || convert(1.25) !== "1.25" || convert(1e21) !== "1e+21") throw 3;
    if (convert(BigInt("9007199254740993")) !== "9007199254740993") throw 4;
    if (convert(Symbol.iterator) !== "Symbol(Symbol.iterator)" || convert(Symbol.for("key")) !== "Symbol(key)") throw 5;
    export const text = convert(a);
    if (text !== "2") throw 6;
  `,
    { text: "2" }
  );
});

test("extra arguments run left to right, and a shadowed String stays a local call", async () => {
  await certified(
    `
    let count = 0;
    const text = String(count += a, count *= 3);
    function local(String) { return String(a); }
    if (text !== "2" || count !== 6 || local(x => x + 1) !== 3) throw 1;
    export { count, text };
  `,
    { count: 6, text: "2" }
  );
});

test("decline object coercion and fresh symbols whose descriptions are unavailable", async () => {
  for (const [arg, text, reason] of [
    ['{ toString() { return "user"; } }', "user", /object is converted to a primitive/],
    ['Symbol("fresh")', "Symbol(fresh)", /description of a fresh symbol/],
  ]) {
    const { verdict, entry } = run(`const a = 2; export const text = String(${arg}); export { a };`, 1);
    assert.equal((await import(entry)).text, text);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, reason);
  }
});

test("String of a moved binding reaches the original uncaught TypeError", async () => {
  const { verdict, entry } = run("const a = 2; throw new TypeError(String(a)); export { a };", 1);
  await assert.rejects(import(entry), { name: "TypeError", message: "2" });
  assert.equal(verdict.reference.end, "threw", JSON.stringify(verdict));
  assert.equal(verdict.reference.position, 1);
});

test("constructing the intrinsic TypeError does not itself throw", async () => {
  await certified(
    `
    const error = new TypeError(String(a));
    if (typeof error !== "object") throw 1;
    export { a };
  `,
    { a: 2 }
  );
});

// Node checks the observations after each unsupported operation in its own realm.
function stopped(body, reason, extraFlags) {
  const { verdict, entry } = run("const a = 2; " + body, 1, extraFlags);
  const native = spawnSync(process.execPath, [fileURLToPath(entry)], { encoding: "utf8" });
  assert.ifError(native.error);
  assert.equal(native.status, 0, native.stderr);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, reason);
  return verdict.reference;
}

test("TypeError message conversion and options can run user code", () => {
  stopped(
    `
    let calls = 0;
    const error = new TypeError({ toString() { calls += 1; return String(a); } });
    if (calls !== 1 || error.message !== "2") throw 1;
  `,
    /unsupported TypeError message coercion or options/
  );
  stopped(
    `
    let calls = 0;
    const error = new TypeError(String(a), { get cause() { calls += 1; return a; } });
    if (calls !== 1 || error.message !== "2" || error.cause !== 2) throw 1;
  `,
    /unsupported TypeError message coercion or options/
  );
});

test("a string message retains isolated UTF-16 code units", async () => {
  await certified(
    String.raw`
    const error = new TypeError(String.fromCharCode(0xd800));
    if (error.message !== String.fromCharCode(0xd800) || error.message.length !== 1) throw a;
    export { a };
  `,
    { a: 2 }
  );
});

for (const name of ["Error", "TypeError", "RangeError"]) {
  test(`${name} preserves identity and prototype through catch and rethrow`, async () => {
    await certified(
      `
      const first = new ${name}(String(a));
      const twin = ${name}(String(a));
      if (first === twin || Object.is(first, twin)) throw 1;
      if (Object.getPrototypeOf(first) !== ${name}.prototype || !(first instanceof Error)) throw 2;
      if (!(first instanceof ${name}) || first.name !== "${name}" || first.message !== "2") throw 3;
      let result;
      try {
        try { throw first; }
        catch (caught) { caught.message = "changed"; throw caught; }
      } catch (again) {
        if (again !== first || !Object.is(again, first) || twin.message !== "2") throw 4;
        result = first.message;
      }
      if (result !== "changed") throw 5;
      export { result };
    `,
      { result: "changed" }
    );
  });
}

test("Node BigInt conversion failures allocate fresh TypeErrors and rethrow the same object", async () => {
  await certified(
    `
    function fail(value) {
      try { BigInt(value); } catch (error) { return error; }
      throw "missing exception";
    }
    const first = fail(null);
    const second = fail(null);
    const missing = fail(undefined);
    if (first === second || first.message !== "Cannot convert null to a BigInt") throw 1;
    if (missing.message !== "Cannot convert undefined to a BigInt") throw 2;
    if (!(first instanceof TypeError) || Object.getPrototypeOf(first) !== TypeError.prototype) throw 3;
    let result;
    try {
      try { BigInt(); }
      catch (error) {
        if (error === missing || error.message !== missing.message) throw 4;
        result = error;
        error.message = String(a);
        throw error;
      }
    } catch (again) {
      if (again !== result || again.message !== "2") throw 5;
    }
    export const message = result.message;
    `,
    { message: "2" }
  );
});

test("an unhandled Node BigInt conversion failure exposes its TypeError", async () => {
  const { verdict, entry } = run("const a = 2; BigInt(null); export { a };", 1);
  assert.equal(verdict.reference.end, "threw");
  await assert.rejects(import(entry), { name: "TypeError", message: "Cannot convert null to a BigInt" });
});

test("a same-message substitute fails the catch identity check", async () => {
  const { verdict, entry } = run(
    `const a = 2;
     const first = new TypeError(String(a));
     try { throw new TypeError(String(a)); }
     catch (caught) { if (caught !== first) throw "substituted"; }`,
    1
  );
  assert.equal(verdict.reference.end, "threw");
  await assert.rejects(import(entry), (value) => value === "substituted");
});

test("unobserved stack properties cannot be mistaken for absent properties", () => {
  for (const expression of [
    "error.stack",
    '"stack" in error',
    'Object.getOwnPropertyDescriptor(error, "stack")',
    "Object.getOwnPropertyNames(error)",
    "delete error.stack",
    "error.stack = a",
    "Object.seal(error)",
    "Object.isFrozen(error)",
    'Object.defineProperty(error, "stack", { value: a })',
  ]) {
    stopped(`const error = new TypeError(String(a)); ${expression};`, /unobserved own/);
  }
});

test("native freeze reaches the unobserved stack descriptor", () => {
  stopped(
    "const error = new TypeError(String(a)); Object.freeze(error);",
    /freezing unobserved own properties/,
    nodeErrors
  );
});

test("a local TypeError uses the replacement constructor", async () => {
  await certified(
    `
    function TypeError(text) { this.message = "local:" + text; }
    export const message = new TypeError(String(a)).message;
    if (message !== "local:2") throw 1;
  `,
    { message: "local:2" }
  );
});

test("replacing the global TypeError stops before construction", () => {
  const reference = stopped(
    `
    TypeError = function Replacement(text) { this.message = "custom:" + text; };
    if (new TypeError(String(a)).message !== "custom:2") throw 1;
  `,
    /an object is written to a property of host value globalThis/
  );
  assert.equal(reference.position, 1);
});

test("an instance reads the live TypeError prototype", async () => {
  await certified(
    `
    const error = new TypeError(String(a));
    const original = TypeError.prototype.constructor;
    const name = TypeError.prototype.name;
    function Replacement() {}
    TypeError.prototype.constructor = Replacement;
    TypeError.prototype.name = "changed";
    const live = error.constructor === Replacement && error.name === "changed";
    TypeError.prototype.name = name;
    TypeError.prototype.constructor = original;
    if (!live) throw 1;
    export { live };
  `,
    { live: true }
  );
});

test("an alternate TypeError new target needs its own prototype", () => {
  stopped(
    `
    class Alternate extends TypeError {}
    const error = new Alternate(String(a));
    if (Object.getPrototypeOf(error) !== Alternate.prototype || error.message !== "2") throw 1;
  `,
    /TypeError construction requires the intrinsic TypeError new target/
  );
});
