import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

const options = { ecmascript: true, flags: ["--renames=off"] };

for (const [file, snapshot, config] of [
  ["entry.mjs", undefined, "config.yaml"],
  ["lexical.mjs", 7, "lexical.yaml"],
]) {
  test(`moving both declarations preserves the early read in ${file}`, async () => {
    const { entry, importOutput, ast } = runSpec("declarations_reads", { ...options, entry: file, config });
    const locals = ast("main/values.mjs").body.flatMap((item) => (item.declaration ?? item).declarations ?? []);
    for (const name of ["current", "snapshot"]) {
      assert.ok(
        locals.some((d) => d.id.name === name && d.init),
        `missing initializer for ${name} in values.mjs`
      );
    }
    for (const api of [await import(entry), await importOutput()]) {
      assert.ok(Object.hasOwn(api, "snapshot"));
      assert.equal(api.snapshot, snapshot);
      assert.equal(api.current, 7);
      assert.equal(api.read(), 7);
    }
  });
}

test("moving only the var initializer would change the snapshot from undefined to 7", () => {
  const { verdict } = runSpec("declarations_reads", { ...options, config: "initialize.yaml", expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("moving only the call would let the hoisted reader access current in its TDZ", () => {
  const { verdict } = runSpec("declarations_reads", {
    entry: "lexical.mjs",
    config: "capture.yaml",
    ...options,
    expected: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});
