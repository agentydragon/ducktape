import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("the moved factory imports the original provider from its new directory", async () => {
  const { entry, importOutput, ast } = runSpec("loaders_provider", {
    entry: "main.mjs",
    chunks: ["provider=provider_module.mjs"],
  });
  const factory = "main/factory.mjs";
  const provider = ast(factory).body.find((item) => item.type === "ImportDeclaration");
  assert.equal(provider.source.value, "../provider_module.mjs");
  const api = await importOutput();
  assert.equal(api.makeConfig, (await importOutput(factory)).makeConfig);
  for (const mod of [await import(entry), api]) {
    assert.deepEqual(mod.makeConfig(), { propKeyA: "a", propKeyB: "b" });
    assert.equal(mod.result, "a:b");
  }
});

test("only the loader assigning its async callback to the memo moves", async () => {
  const { entry, importOutput } = runSpec("loaders_memo", { ecmascript: true, flags: ["--renames=on"] });
  const resource = await importOutput("main/resource.mjs");
  assert.deepEqual(Object.keys(resource), ["label_resource"]);
  const api = await importOutput();
  assert.equal(api.loadLabel, resource.label_resource);
  for (const mod of [await import(entry), api]) {
    assert.equal(mod.result, "load:first:a");
    const cache = [];
    const load = mod.loadLabel(cache, "second");
    assert.equal(mod.loadLabel(cache, "second"), load);
    assert.equal(await load("b"), "load:second:b");
  }
});

test("rebasing a dynamic import preserves the surrounding callable text", async () => {
  const { entry, importOutput } = runSpec("loaders_specifier");
  const original = await import(entry);
  const api = await importOutput();
  assert.equal(api.load, (await importOutput("main/loader.mjs")).load);
  assert.equal(await api.load(), api);
  assert.equal(api.load.toString(), original.load.toString().replace("./entry.mjs", "../entry.mjs"));
});
