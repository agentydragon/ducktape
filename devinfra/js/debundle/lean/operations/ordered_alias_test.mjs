import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { runSpec } from "./cli_fixture.mjs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

async function checkAlias(source, retained = false) {
  const { entry, out, verdict, ast } = runSpec("ordered_alias", { entry: source, ecmascript: true });
  execFileSync(process.env.ORDERED_ALIAS, [entry]);
  if (retained) execFileSync(process.env.ORDERED_ALIAS, [entry, "retained"]);
  assert.deepEqual(verdict.modules.toSorted(), [source, "main/values.mjs"].sort());
  assert.ok(
    ast("main/values.mjs").body.some((item) => {
      const declaration = item.declaration ?? item;
      return declaration.type === "FunctionDeclaration" && declaration.id.name === "change";
    })
  );
  for (const file of [entry, path.join(out, source)]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.equal(api.live, 42);
    assert.equal(api.twin, 10);
    if (retained) assert.equal(api.read(), 10);
  }
}

test("a suspended function and retained closure read the alias imported from the split provider", () =>
  checkAlias("entry.mjs", true));

test("an inline async callee captures the alias, not its initially equal twin", () => checkAlias("inline.mjs"));
