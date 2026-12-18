import assert from "node:assert/strict";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSpec } from "./cli_fixture.mjs";

const fixture = "functions_pipeline";

for (const config of ["config.yaml", "caller.yaml"]) {
  test(`composed calls see a replacement across modules: ${config}`, async () => {
    const { entry, importOutput } = runSpec(fixture, { config, flags: ["--renames=off"] });
    const source = pathToFileURL(entry);
    source.searchParams.set("layout", config);
    const emitted = await importOutput();
    assert.equal((await importOutput("main/double.mjs")).twice, emitted.twice);
    assert.equal((await importOutput("main/change.mjs")).step, emitted.step);
    if (config === "caller.yaml") assert.equal((await importOutput("main/compose.mjs")).run, emitted.run);
    for (const api of [await import(source), emitted]) {
      assert.equal(api.run(4), 10);
      api.reverse();
      assert.equal(api.run(4), 6);
    }
  });
}

test("a writer cannot replace a function through an import", () => {
  const { verdict } = runSpec(fixture, { config: "separated.yaml", flags: ["--renames=off"], expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/i);
});
