import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const source = readFileSync(new URL("../../fixtures/d1_denial/entry.mjs", import.meta.url), "utf8");
const early = source.replace("let live = 0", "let live = 1");
const dormant = source.replace("receive(deny)", "receive(grant)");

async function observe(text, refuse) {
  let saved;
  const events = [];
  globalThis.register = (fn) => {
    saved = fn;
  };
  globalThis.decide = (value) => {
    events.push(["callback", saved(value)]);
    if (refuse) throw "refused";
    return false;
  };
  globalThis.report = (value) => events.push(["report", value]);
  try {
    const loaded = import(`data:text/javascript,${encodeURIComponent(text)}#${refuse}`);
    if (refuse) {
      await assert.rejects(loaded, (reason) => reason === "refused");
    } else {
      const ns = await loaded;
      await ns.watch;
      assert.equal(ns.send, saved);
      assert.equal(ns.current, 2);
    }
    return events;
  } finally {
    delete globalThis.register;
    delete globalThis.decide;
    delete globalThis.report;
  }
}

test("matching callback returns and reports can hide a reply-dependent prefix", async () => {
  for (const [text, refuse] of [
    [early, false],
    [dormant, true],
  ]) {
    const baseline = await observe(source, refuse);
    assert.deepEqual(baseline, [
      ["callback", 7],
      ["report", refuse ? 7 : 2],
    ]);
    assert.deepEqual(await observe(text, refuse), baseline);
  }
  execFileSync(process.env.DECISION_PREFIX, [source, early, dormant], { stdio: "inherit" });
});
