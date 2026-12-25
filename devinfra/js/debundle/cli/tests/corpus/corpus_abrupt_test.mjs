import assert from "node:assert/strict";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

import { runSpec } from "../../cli_fixture.mjs";

function exercise(api) {
  assert.equal(api.balance, 0);
  const reason = {};
  assert.throws(
    () => api.adjust(4, reason),
    (error) => error === reason
  );
  assert.equal(api.read(), 5);
  assert.equal(api.adjust(2, null), 7);
  assert.equal(api.read(), 8);
  assert.equal(api.balance, 8);
}

for (const layout of ["inline", "split"]) {
  test(`finally updates the live balance on throw and return: ${layout} reader`, async () => {
    const { entry, importOutput } = runSpec("abrupt_balance", { config: layout + ".yaml" });
    const original = pathToFileURL(entry);
    original.searchParams.set("layout", layout);
    exercise(await import(original));
    const api = await importOutput();
    assert.equal((await importOutput("main/account.mjs")).adjust, api.adjust);
    if (layout === "split") assert.equal((await importOutput("main/view.mjs")).read, api.read);
    exercise(api);
  });
}
