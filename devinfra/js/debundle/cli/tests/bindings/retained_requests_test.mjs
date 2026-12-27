import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { certifyStartup } from "../../check_move.mjs";
import { observeModule } from "../../../testing/observe_module.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

test("an importer keeps earlier requests whose last named uses moved into split modules", async () => {
  const source = `
    const order = [];
    function record(label) { order.push(label); }
    const unit = 1;
    const first = (record("first"), unit);
    const second = (record("second"), unit + 1);
    const third = first + 2;
    record("entry");
    export { order, second, third };
  `;
  const staged = stageSelectorSpec(
    source,
    [
      { id: "shared", members: ["order", "record", "unit"] },
      { id: "first", members: ["first"], imports: ["shared"] },
      { id: "second", members: ["second"], imports: ["shared"] },
      { id: "third", members: ["third"], imports: ["first"] },
    ],
    {
      chunkImports: ["shared", "first", "second", "third"],
      importOrder: ["shared", "first", "second", "third"],
    }
  );
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), [
    "entry.mjs",
    "main/first.mjs",
    "main/second.mjs",
    "main/shared.mjs",
    "main/third.mjs",
  ]);
  const entry = readFileSync(path.join(staged.out, "entry.mjs"), "utf8");
  assert.match(entry, /import\s+"\.\/main\/first\.mjs"[\s\S]*"\.\/main\/second\.mjs"/);
  const thirdModule = readFileSync(path.join(staged.out, "main", "third.mjs"), "utf8");
  assert.match(thirdModule, /import\s*\{[^}]*\bfirst\b[^}]*\}\s*from\s*"\.\/first\.mjs"/);
  const original = observeModule(staged.entry);
  const emitted = observeModule(path.join(staged.out, "entry.mjs"));
  assert.deepEqual(emitted, original);
  for (const tree of [staged.entry, path.join(staged.out, "entry.mjs")]) {
    const { order, second, third } = await import(tree);
    assert.deepEqual(order, ["first", "second", "entry"]);
    assert.deepEqual([second, third], [2, 3]);
  }
});
