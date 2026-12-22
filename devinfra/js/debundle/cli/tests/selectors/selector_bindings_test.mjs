import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("the callback rename keeps the registered writer and its public live binding", async () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures/d1_denial");
  const out = process.env.TEST_TMPDIR;
  execFileSync(process.env.SELECTOR_BINDINGS, [fixture, out], { stdio: "inherit" });
  let saved;
  const reported = [];
  globalThis.register = (fn) => {
    saved = fn;
  };
  globalThis.decide = (value) => {
    assert.equal(saved(value), 7);
    return false;
  };
  globalThis.report = (value) => {
    reported.push(value);
  };
  try {
    const ns = await import(pathToFileURL(path.join(out, "emitted/entry.mjs")));
    await ns.watch;
    assert.deepEqual(reported, [2]);
    assert.equal(ns.current, 2);
    assert.equal(ns.send, saved);
    assert.equal(saved.name, "deliver");
    saved(11);
    assert.equal(ns.current, 11);
  } finally {
    delete globalThis.register;
    delete globalThis.decide;
    delete globalThis.report;
  }
});
