import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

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

test("an alternate TypeError new target needs its own prototype", async () => {
  const { verdict, entry } = run(
    `
    const a = 2;
    class Alternate extends TypeError {}
    export const error = new Alternate(String(a));
  `,
    1
  );
  assert.equal((await import(entry)).error.message, "2");
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /TypeError requires its intrinsic new target/);
});
