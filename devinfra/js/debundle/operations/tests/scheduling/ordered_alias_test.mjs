import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { runSpec } from "../../cli_fixture.mjs";
import { test } from "node:test";

async function checkAlias(source, retained = false) {
  const { entry, importOutput, verdict, ast } = runSpec("ordered_alias", { entry: source, ecmascript: true });
  execFileSync(process.env.ORDERED_ALIAS, [entry]);
  if (retained) execFileSync(process.env.ORDERED_ALIAS, [entry, "retained"]);
  assert.deepEqual(verdict.modules.toSorted(), [source, "main/values.mjs"].sort());
  assert.ok(
    ast("main/values.mjs").body.some((item) => {
      const declaration = item.declaration ?? item;
      return declaration.type === "FunctionDeclaration" && declaration.id.name === "change";
    })
  );
  for (const api of [await import(entry), await importOutput()]) {
    assert.equal(await api.result, 42);
    assert.equal(api.live, 42);
    assert.equal(api.twin, 10);
    if (retained) assert.equal(api.read(), 10);
  }
}

test("a suspended function and retained closure read the alias imported from the split provider", () =>
  checkAlias("entry.mjs", true));

test("an inline async callee captures the alias, not its initially equal twin", () => checkAlias("inline.mjs"));
