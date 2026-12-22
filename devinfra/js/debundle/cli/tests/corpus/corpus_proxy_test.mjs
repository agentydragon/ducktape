import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

async function ordered(entry, config = "config.yaml") {
  const split = runSpec("proxy_constructor", { entry, ecmascript: true, config });
  const emitted = await split.importOutput();
  assert.equal(emitted.b, (await split.importOutput("main/middle.mjs")).b);
  return [await import(split.entry), emitted];
}

// Grouping c with a moves it before b. Both layouts keep b in its own module.
function refuseGrouping(entry, config = "grouped.yaml") {
  const { verdict } = runSpec("proxy_constructor", { entry, ecmascript: true, config, expected: 1 });
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units/);
}

for (const [entry, kind] of [
  ["entry.mjs", "an object literal"],
  ["proxy.mjs", "a Proxy target"],
]) {
  test(`nested method keys in ${kind} run in declaration order`, async () => {
    for (const { trace, a, b, c } of await ordered(entry)) {
      assert.deepEqual(trace, ["a", "b", "c"]);
      // push returns the new length, which becomes the method's property key.
      assert.equal(typeof a.nested[1], "function");
      assert.equal(typeof b.nested[2], "function");
      assert.equal(typeof c.nested[3], "function");
    }
    refuseGrouping(entry);
  });
}

test("Proxy construction with fresh arguments keeps writes to each target independent", async () => {
  const entry = "fresh.mjs";
  for (const { trace, a, b, c } of await ordered(entry, "fresh.yaml")) {
    assert.deepEqual(trace, [1, 2, 3]);
    b.value = 42;
    assert.deepEqual([a.value, b.value, c.value], [1, 42, 3]);
  }

  // TODO: certify grouped.yaml with the same observations once the checker
  // proves that both lookups return the intrinsic Proxy without effects
  // and each construction only allocates its own target, handler and proxy.
  refuseGrouping(entry, "fresh_grouped.yaml");
});
