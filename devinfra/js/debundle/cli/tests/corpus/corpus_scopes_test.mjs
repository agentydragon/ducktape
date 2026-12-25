import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("renames preserve default references and shadowed callback parameters", async () => {
  const { entry, importOutput, verdict } = runSpec("scopes_defaults", { flags: ["--renames=on"] });
  assert.deepEqual(Object.fromEntries(verdict.renames.map(({ binding, to }) => [binding, to])), {
    q: "fallback",
    b: "invoke",
  });

  const emitted = await importOutput();
  const callbacks = await importOutput("main/callbacks.mjs");
  assert.equal(emitted.q, callbacks.fallback);
  assert.equal(emitted.b, callbacks.invoke);
  assert.equal(emitted.makeReader, (await importOutput("main/readers.mjs")).makeReader);

  for (const api of [await import(entry), emitted]) {
    const payload = () => 2;
    assert.equal(api.b({}), 1);
    assert.equal(api.b({ a: payload }), 2);

    // The returned functions must retain separate captures after makeReader returns.
    const fromDefault = api.makeReader({});
    const fromArgument = api.makeReader({ use: ({ a }) => a() + 10 });
    assert.deepEqual(fromArgument({ payload }), { item: { size: 12 } });
    assert.deepEqual(fromDefault({ payload }), { item: { size: 2 } });
  }
});
