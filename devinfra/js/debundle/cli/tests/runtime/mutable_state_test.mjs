import assert from "node:assert/strict";
import { copyFileSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { debundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "mutable_state");
const entry = path.join(fixture, "entry.mjs");

test("the public live binding and the retained reader follow both moved writers", () => {
  const { out, verdict } = runSpec("mutable_state");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/counter.mjs"]);
  const body = parseModule(path.join(out, "entry.mjs")).body;
  const imports = body
    .filter((node) => node.type === "ImportDeclaration")
    .map((node) => [node.source.value, node.specifiers.map((spec) => spec.local.name).toSorted()]);
  assert.deepEqual(imports, [["./main/counter.mjs", ["count", "increment", "subtract"]]]);

  const consumer = path.join(fixture, "consumer.mjs");
  const splitConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, splitConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, {
    output: "",
    exports: {
      observations: [
        [0, 0],
        [1, 1, 1],
        [2, 2, 2],
        [-1, -1, -1],
        [0, 0, 0],
      ],
    },
  });
  assert.deepEqual(observeModule(splitConsumer), original);
});

test("refuse a move that separates either writer from its binding, including on a later step", () => {
  const source = readFileSync(entry, "utf8");
  const requests = [
    { counter: [binding("count")] },
    { counter: [binding("increment")] },
    { counter: [binding("count"), binding("increment")] },
    { counter: [binding("count"), binding("subtract")] },
    { counter: [binding("count"), binding("increment")], writer: [binding("subtract")] },
  ];
  for (let index = 0; index < requests.length; index++) {
    const owners = requests[index];
    const ownerImportsByName = Object.fromEntries(
      Object.keys(owners)
        .filter((owner) => owner === "writer" || owners[owner].length === 1 || owner === "counter")
        .map((owner) => [owner, owner === "writer" ? [{ module: "counter" }] : [{ chunk: "main" }]])
    );
    const spec = stageSpec(source, [], { owners, ownerImportsByName });
    const verdict = debundle(specArgs(spec), 1);
    assert.match(verdict.reason, /assignment to imported binding count/);
  }
});
