import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

function run(text, status) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "string-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "moves.json");
  const out = path.join(root, "out");
  writeFileSync(entry, text);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "value.mjs", units: [0] }]));
  const flags = ["--host-promise", "ecmascript", "--reference-error-realm", "node"];
  const child = spawnSync(process.env.OPERATIONS, [...flags, entry, log, out], { encoding: "utf8" });
  assert.ifError(child.error);
  assert.equal(child.status, status, child.stdout + child.stderr);
  const verdict = JSON.parse(child.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(existsSync(out), status === 0);
  if (status !== 0) assert.equal(verdict.certificateStartup, undefined);
  return { verdict, entry: pathToFileURL(entry), emitted: pathToFileURL(path.join(out, "entry.mjs")) };
}

async function certified(body, expected) {
  const { verdict, entry, emitted } = run("const a = 2; " + body, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, { world: "reference", end: "normal", candidateCertifiedNormal: true });
  for (const url of [entry, emitted]) assert.deepEqual({ ...(await import(url)) }, expected);
}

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
  assert.equal(verdict.reference.end, "stopped", JSON.stringify(verdict));
  assert.equal(verdict.reference.cause, "engine-error");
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
function stopped(body, reason) {
  const { verdict, entry } = run("const a = 2; " + body, 1);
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
    /TypeError requires one string message/
  );
  stopped(
    `
    let calls = 0;
    const error = new TypeError(String(a), { get cause() { calls += 1; return a; } });
    if (calls !== 1 || error.message !== "2" || error.cause !== 2) throw 1;
  `,
    /TypeError requires one string message/
  );
});

test("a lone surrogate cannot round-trip through the engine error text", () => {
  stopped(
    String.raw`
    const error = new TypeError("\ud800");
    if (error.message.length !== 1 || error.message.charCodeAt(0) !== 0xd800) throw a;
  `,
    /TypeError requires a well-formed string/
  );
});

test("equal error payloads do not establish object identity", () => {
  for (const [other, equal] of [
    ["first", true],
    ["new TypeError(String(a))", false],
  ]) {
    const setup = `const first = new TypeError(String(a)); const other = ${other};`;
    stopped(`${setup} if ((first === other) !== ${equal}) throw 1;`, /two engine errors are compared/);
    stopped(
      `${setup} if (Object.is(first, other) !== ${equal}) throw 1;`,
      /Object.is requires known JavaScript identities/
    );
  }
});

test("a property read stays unsupported even after catching the error", () => {
  stopped(
    `
    const error = new TypeError(String(a));
    if (error.message !== "2") throw 1;
  `,
    /a property of an engine error/
  );
  stopped(
    `
    try { throw new TypeError(String(a)); }
    catch (error) { if (error.message !== "2") throw 1; }
  `,
    /a property of an engine error/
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
    /opaque code/
  );
  assert.equal(reference.position, 1);
});

test("inherited reads can see changes to TypeError.prototype", () => {
  stopped(
    `
    function Replacement() {}
    TypeError.prototype.constructor = Replacement;
    const error = new TypeError(String(a));
    if (error.constructor !== Replacement) throw 1;
  `,
    /a property of an engine error/
  );
  stopped(
    `
    TypeError.prototype.name = "changed";
    const error = new TypeError(String(a));
    if (error.name !== "changed") throw 1;
  `,
    /a property of an engine error/
  );
});

test("an alternate TypeError new target needs its own prototype", () => {
  stopped(
    `
    class Alternate extends TypeError {}
    const error = new Alternate(String(a));
    if (Object.getPrototypeOf(error) !== Alternate.prototype || error.message !== "2") throw 1;
  `,
    /TypeError requires its intrinsic new target/
  );
});
