import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

test("standalone selectors keep both duplicate claims refused, and publish the surviving alias", async () => {
  const claims = "selector_gate/claims";
  const { verdict: strict } = runSpec(claims, { flags: ["--renames=on"], expected: 1 });
  assert.match(strict.reason, /number/);

  async function check(options, name) {
    const { importOutput, verdict } = runSpec(claims, options);
    const { read } = await importOutput();
    assert.equal(read(), 7);
    assert.equal(read.name, name);
    return verdict;
  }
  await check({ flags: ["--renames=off"] }, "render");
  const partial = await check({ flags: ["--keep-going", "--renames=on"], expected: 2 }, "display");
  assert.deepEqual(
    partial.refused.map((r) => r.request.binding),
    ["a", "b"]
  );
  assert.deepEqual(
    partial.renames.map((r) => r.binding),
    ["render"]
  );
});

test("two public names follow a captured write, but the startup snapshot cannot precede it", async () => {
  const live = "selector_gate/live";
  const { entry, importOutput, verdict, ast } = runSpec(live);
  // The entry schedules the credit before the snapshot; post reads state.
  const requests = ast("main/post.mjs").body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    requests.map((s) => s.source.value),
    ["./state.mjs"]
  );
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/post.mjs", "main/report.mjs", "main/state.mjs"]);

  // Calls after startup exercise the public entry independently of the startup certificate.
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(Object.keys(api), ["available", "credit", "detach", "read", "snapshot", "total"]);
    assert.equal(api.total, 5);
    const saved = api.read;
    const write = api.credit;
    api.detach();
    assert.notEqual(saved, api.read);
    assert.equal(saved(), 5);
    assert.equal(api.read(), 5);
    await Promise.resolve(4).then(write);
    assert.equal(saved(), 9);
    assert.equal(api.read(), 5);
    assert.equal(api.available, 9);
    api.credit(1);
    assert.equal(api.total, 10);
    assert.equal(api.snapshot, 5);
  }
  const early = runSpec(live, { config: "early.yaml", expected: 1 });
  assert.ok(early.verdict.refusal.scheduleFailure);
});
