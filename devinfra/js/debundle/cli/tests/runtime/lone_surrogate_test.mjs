import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { certifyMove, movedLeaf, stageMove, standardBuiltins } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "lone_surrogate");

test("strings with isolated surrogates move and keep their exact code units", () => {
  const out = path.join(process.env.TEST_TMPDIR, "lone-surrogate-split");
  const run = spawnSync(
    process.env.DEBUNDLE,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "high.mjs", "patterns.mjs"]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, {
    output:
      "5 8 19 true plain\n" +
      "5b d800 2d dbff 5d | 5c 5c 5b 5e d800 2d dfff 5d | " +
      "28 5c 5c 5b 61 2d 7a 5d 2b 7c 5c 5c 5b 5e d800 2d dfff 5d 29 | 5c 5c 5b 61 2d 7a 5d 2b | plain\n" +
      "true false true\n",
    exports: {},
  });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("template text with isolated surrogates keeps its exact code units", () => {
  // Startup reaches a certified normal end only where the model reads the same code units as the engine.
  const source = `const first = "x";
    const units = (s) => [s.length, s.charCodeAt(0), s.charCodeAt(s.length - 1)];
    const tag = (strings) => [...units(strings[0]), ...units(strings[1]), strings.raw[0]];
    export const plain = units(\`\\uD83D\${first}\\uDE00\`);
    export const joined = \`\\uD83D\\uDE00\`.length;
    export const tagged = tag\`[\\uD800-\\uDBFF]\${first}\\uDC00\`;
    if (plain[0] !== 3 || plain[1] !== 0xd83d || plain[2] !== 0xde00) throw 1;
    if (tagged[0] !== 5 || tagged[3] !== 1 || tagged[4] !== 0xdc00) throw 2;`;
  const { entry, operation, out } = stageMove(source, [0, 1, 2, 3, 4, 5], movedLeaf);
  certifyMove(entry, operation, out, standardBuiltins);
  const expected = {
    output: "",
    exports: {
      plain: [3, 0xd83d, 0xde00],
      joined: 2,
      tagged: [5, 0x5b, 0x5d, 1, 0xdc00, 0xdc00, "[\\uD800-\\uDBFF]"],
    },
  };
  for (const file of [entry, path.join(out, "entry.mjs")]) assert.deepEqual(observeModule(file), expected);
});
