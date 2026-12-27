import assert from "node:assert/strict";
import { copyFileSync, existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_function");

const original = observeModule(path.join(fixture, "consumer.mjs"));
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");

test("the opaque function fixture observes hoisted calls, async and generator functions", () => {
  assert.deepEqual(original, {
    output: "9 early:3\n21 1,4,7 late:7 2\nAsyncFunction GeneratorFunction\n13 scaled,1,steps,1\n",
    exports: {},
  });
});

test("move functions with opaque bodies that the entry calls before their declarations", () => {
  const spec = stageSpec(source, [], {
    owners: {
      values: [binding("offset")],
      functions: [binding("scale"), binding("total"), binding("scaled"), binding("steps")],
    },
    ownerImportsByName: { functions: [{ module: "values" }] },
  });
  const { out } = spec;
  const verdict = debundle(specArgs(spec, ["--placement-only"]));
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/functions.mjs", "main/values.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

function rejectBinding(name, reason) {
  const spec = stageSpec(source, [binding(name)], { owner: "worker", ownerImports: [{ chunk: "main" }] });
  const { out } = spec;
  const verdict = debundle(specArgs(spec), 1);
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse to move an opaque function away from a binding it writes", () => {
  rejectBinding("describe", /assignment to imported binding calls/);
});

test("refuse an opaque function whose capture would resolve through a new entry export", () => {
  // `total` reads `scale`, which would stay in the entry and become a cyclic import.
  rejectBinding("total", /entry exports (?:do not resolve|resolve to different linked cells)/);
});
