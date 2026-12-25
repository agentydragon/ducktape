import assert from "node:assert/strict";
import { test } from "node:test";

import { runSpec } from "../../cli_fixture.mjs";

function exercise(api) {
  assert.equal(api.opening, 6);
  assert.equal(api.calls, 1);
  const other = api.counter(20);
  const reason = {};
  assert.throws(
    () => api.next(3, reason),
    (error) => error === reason
  );
  assert.equal(api.calls, 2);
  assert.equal(other(1), 21);
  assert.equal(api.next(2), 11);
  assert.equal(api.calls, 4);
}

test("a startup-created counter retains its write on throw and shares only the call count", async () => {
  const { entry, importOutput } = runSpec("combinations_counter", { config: "with_writer.yaml" });
  exercise(await import(entry));
  const api = await importOutput();
  const owner = await importOutput("main/counts.mjs");
  assert.equal(owner.counter, api.counter);
  exercise(api);
  assert.equal(owner.calls, 4);
});

test("moving the count without its nested writer would write an imported binding during startup", () => {
  const { verdict } = runSpec("combinations_counter", { config: "without_writer.yaml", expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
});
