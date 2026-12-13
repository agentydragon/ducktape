import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

// Move the saved method into a dependency. Each module checks its own results
// so the native input and output also fail on a wrong Boolean or a missing throw.
function check(body, { end = "normal", error, promise = "ecmascript" } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "has-own-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(entry, `const owns = Object.hasOwn;\n${body}`);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "method.mjs", units: [0] }]));
  const native = observeModule(entry);
  assert.deepEqual(native, error ? { output: "", error } : { output: "", exports: {} });
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", promise, entry, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  const accepted = end === "normal";
  assert.equal(run.status, accepted ? 0 : 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.reference.end, end, run.stdout);
  assert.equal(existsSync(out), accepted);
  if (accepted) {
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), native);
  } else {
    assert.equal(verdict.certificateStartup, undefined);
  }
  return verdict.reference;
}

test("Object.hasOwn checks own descriptors without reading getters or the prototype", () => {
  check(`
    const record = Object.create({ inherited: true });
    Object.defineProperty(record, "hidden", { get() { throw 1; } });
    const proxy = new Proxy(record, { getOwnPropertyDescriptor: null, get() { throw 2; } });
    if (typeof owns !== "function" || owns !== Object.hasOwn) throw 3;
    if (!owns(record, "hidden") || owns(record, "inherited")) throw 4;
    if (!Object.hasOwn(proxy, "hidden") || owns(proxy, "inherited")) throw 5;
    if (owns(Object.create(null), "toString")) throw 6;
  `);
});

test("Object.hasOwn preserves symbol identity and converts primitive keys", () => {
  check(`
    const key = Symbol("key");
    const record = { [key]: 1, [Symbol.iterator]: 2, 0: false, true: 1, undefined: 0 };
    if (!owns(record, key) || owns(record, Symbol("key")) || !owns(record, Symbol.iterator)) throw 1;
    if (!owns(record, -0) || !owns(record, true) || !owns(record)) throw 2;
    if (!owns("😀", 1) || owns("😀", 2) || !owns("", "length")) throw 3;
    if (owns(false, "valueOf") || owns(42, "toString") || owns(key, "description")) throw 4;
  `);
});

test("Object.hasOwn rejects nullish receivers before key conversion", () => {
  check(`
    let count = 0;
    const key = { toString() { throw 42; } };
    try { owns(null, key); } catch (e) { if (e === 42) throw e; count++; }
    try { owns(undefined, key); } catch (e) { if (e === 42) throw e; count++; }
    if (count !== 2) throw 1;
  `);
  assert.equal(check("owns();", { end: "stopped", error: "TypeError" }).cause, "engine-error");
});

test("Object.hasOwn stops at effectful key conversion and descriptor traps", () => {
  for (const [body, reason] of [
    ["owns({}, { toString() { throw new RangeError(); } });", "an object is converted to a primitive"],
    [
      'owns(new Proxy({}, { getOwnPropertyDescriptor() { throw new RangeError(); } }), "k");',
      "unsupported Proxy getOwnPropertyDescriptor trap",
    ],
    [
      'owns(new Proxy({}, { get getOwnPropertyDescriptor() { throw new RangeError(); } }), "k");',
      "unsupported Proxy getOwnPropertyDescriptor trap",
    ],
  ]) {
    const reference = check(body, { end: "stopped", error: "RangeError" });
    assert.equal(reference.reason, reason);
  }
});

test("Object.hasOwn needs its own observation and cannot assume stability across a host write", () => {
  const missing = check('if (!owns({ x: 1 }, "x")) throw 1;', { end: "stopped", promise: "native-object-freeze" });
  assert.deepEqual(missing.unansweredHostRef, { kind: "property", receiver: "%Object%", key: "hasOwn" });
  const changed = check(
    `
    Object.hasOwn = () => false;
    if (Object.hasOwn({ x: 1 }, "x") || !owns({ x: 1 }, "x")) throw 1;
  `,
    { end: "stopped" }
  );
  assert.equal(changed.reason, "an object is written to a property of host value %Object%");
});
