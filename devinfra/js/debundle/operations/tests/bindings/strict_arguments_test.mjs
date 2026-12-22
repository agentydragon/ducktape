import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

function capture() {
  return arguments;
}

test("Node distinguishes strict arguments from an ordinary descriptor replica", () => {
  const args = capture(3);
  const alias = args;
  const descriptors = Object.getOwnPropertyDescriptors;
  const copy = Object.create(Object.getPrototypeOf(args), descriptors(args));
  const tag = (value) => Object.prototype.toString.call(value);
  function compare() {
    assert.equal(Object.getPrototypeOf(args), Object.getPrototypeOf(copy));
    assert.deepEqual(descriptors(args), descriptors(copy));
    assert.equal(tag(alias), "[object Arguments]");
    assert.equal(tag(copy), "[object Object]");
  }
  compare();
  for (const obj of [alias, copy]) {
    obj[0] = 4;
    delete obj.length;
    delete obj[Symbol.iterator];
    Object.setPrototypeOf(obj, null);
  }
  compare();
  for (const obj of [alias, copy]) {
    obj[Symbol.toStringTag] = "Custom";
    assert.equal(tag(obj), "[object Custom]");
    delete obj[Symbol.toStringTag];
    Object.freeze(obj);
  }
  compare();
  assert.throws(() => alias.callee, TypeError);
});

test("strict arguments retain ordinary properties but do not map to parameters", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "strict-arguments-"));
  const entry = path.join(dir, "entry.mjs");
  const moves = path.join(dir, "moves.json");
  const out = path.join(dir, "out");
  writeFileSync(
    entry,
    `
    function capture(value) {
      const a = arguments;
      value = 2;
      if (a[0] !== 1) throw 1;
      a[0] = 3;
      if (value !== 2) throw 2;
      return () => arguments;
    }
    const read = capture(1);
    const alias = read();
    alias[4] = 9;
    if (read() !== alias || read().length !== 1 || read()[0] !== 3) throw 3;
    delete alias.length;
    Object.setPrototypeOf(alias, null);
    Object.freeze(alias);
    if (read().length !== undefined || !Object.isFrozen(read())) throw 4;
    export const result = read()[4];
  `
  );
  writeFileSync(
    moves,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "capture.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["capture.mjs"] },
      },
    ])
  );
  const expected = { exports: { result: 9 }, output: "" };
  assert.deepEqual(observeModule(entry), expected);
  for (const freeze of [false, true]) {
    const flags = ["--host-promise", "ecmascript"];
    if (freeze) flags.push("--host-promise", "native-object-freeze");
    const run = spawnSync(process.env.OPERATIONS, [...flags, entry, moves, out], { encoding: "utf8" });
    assert.ifError(run.error);
    assert.equal(run.status, freeze ? 0 : 1, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    if (!freeze) {
      assert.equal(verdict.reference.end, "stopped");
      assert.match(verdict.reference.reason, /%Object%\.freeze/);
      assert.equal(existsSync(out), false);
      continue;
    }
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
  }
});
