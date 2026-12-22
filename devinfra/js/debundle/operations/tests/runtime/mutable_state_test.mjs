import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "mutable_state");
const entry = path.join(fixture, "entry.mjs");

test("the public live binding and the retained reader follow both moved writers", () => {
  const out = path.join(process.env.TEST_TMPDIR, "counter");
  const result = execFileSync(process.env.OPERATIONS, [entry, path.join(fixture, "operations.json"), out]);
  assert.deepEqual(JSON.parse(result).modules.toSorted(), ["counter.mjs", "entry.mjs"]);
  const body = parseModule(path.join(out, "entry.mjs")).body;
  const imports = body
    .filter((node) => node.type === "ImportDeclaration")
    .map((node) => [node.source.value, node.specifiers.map((spec) => spec.local.name).toSorted()]);
  assert.deepEqual(imports, [["./counter.mjs", ["count", "increment", "subtract"]]]);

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
  const [together] = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  for (const request of [
    [{ ...together, units: [0] }],
    [{ ...together, units: [1] }],
    [{ ...together, units: [0, 1] }],
    [{ ...together, units: [0, 2] }],
    [
      together,
      {
        source: "counter.mjs",
        target: "writer.mjs",
        units: [1],
        importOrder: ["counter.mjs"],
        imports: { "counter.mjs": ["writer.mjs"], "entry.mjs": ["counter.mjs", "writer.mjs"] },
      },
    ],
  ]) {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "split-writer-"));
    const operations = path.join(tmp, "move.json");
    writeFileSync(operations, JSON.stringify(request));
    const out = path.join(tmp, "out");
    const run = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
    assert.ifError(run.error);
    assert.equal(run.status, 1, run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /assignment to imported binding count/);
    assert.equal(existsSync(out), false);
  }
});
