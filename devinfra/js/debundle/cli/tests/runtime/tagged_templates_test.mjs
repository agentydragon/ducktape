import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "tagged_templates");

// The checked graph runs each tag and mutates the Set during startup.
// Node reports on the actual template objects returned by that graph.
const observer = path.join(fixture, "observe.mjs");
const original = observeModule(observer);

function observe(out) {
  const file = path.join(out, "observe.mjs");
  copyFileSync(observer, file);
  return observeModule(file);
}

test("each site has one frozen template object with its raw strings", () => {
  assert.deepEqual(original, {
    output:
      "true false 2\n" +
      '[["a","A"],["a","\\\\x41"],["a","A"],["a","\\\\x41"]]\n' +
      "true true 0,1\n" +
      'true [[null,""],["\\\\unicode\\\\x",""]] true\n' +
      "b 7\n",
    exports: {},
  });
});

test("moved sites keep their template object identity, strings and member receivers", () => {
  const { out, verdict } = runSpec("tagged_templates", { modules: ["one.yaml", "rest.yaml", "bar.yaml"] });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/bar.mjs", "main/one.mjs", "main/rest.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observe(out), original);
});

test("a graph input keeps its tagged result when the provider constant moves", async () => {
  const { importOutput, verdict } = runSpec("tagged_templates", {
    entry: "graph/consumer.mjs",
    config: "graph.yaml",
    chunks: ["provider=graph/provider/entry.mjs"],
    modules: ["graph/provider/bar.yaml"],
  });
  assert.ok(verdict.modules.includes("graph/provider/provider/bar.mjs"), JSON.stringify(verdict.modules));
  const consumer = await importOutput();
  assert.equal(consumer.bar, 7);
  assert.deepEqual(consumer.result[0], ["a", "A"]);
  assert.deepEqual(consumer.result[0].raw, ["a", "\\x41"]);
  assert.equal(consumer.result[1], 1);
});
