import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "import_meta_env");
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");
const premise = ["--host-premise", "import-meta-absent-env"];

/** A copy of the fixture whose entry is `entry`, with the consumer beside it. */
function input(entry) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "import-meta-env-"));
  writeFileSync(path.join(dir, "entry.mjs"), entry);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(dir, "consumer.mjs"));
  return dir;
}

function run(flags, dir, units, expectedExit) {
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "vanilla.mjs", units }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, path.join(dir, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture reads import.meta.env as undefined in Node", () => {
  assert.deepEqual(original, { output: "atom1:counter atom2 true true\n", exports: {} });
});

for (const [name, flags, premises] of [
  ["the premise alone", premise, [{ id: "import-meta-absent-env", source: "flag" }]],
  [
    "the premise on top of standard-globals",
    ["--host-profile", "standard-globals", ...premise],
    [
      { id: "unreplaced-Math", source: "profile:standard-globals" },
      { id: "unreplaced-Symbol", source: "profile:standard-globals" },
      { id: "import-meta-absent-env", source: "flag" },
    ],
  ],
]) {
  test(`import.meta.env readers move under ${name}`, () => {
    const dir = input(source);
    const { verdict, out } = run(flags, dir, [0, 1, 2], 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "vanilla.mjs"]);
    assert.deepEqual(
      verdict.hostAssumptions.premises.map(({ id, source }) => ({ id, source })),
      premises
    );
    assert.match(readFileSync(path.join(out, "vanilla.mjs"), "utf8"), /import\.meta\.env/);
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

const pinned = /unit 1 uses import\(\) or import\.meta and must stay/;
const exported = "export { atom, devStore, url };";

for (const [name, flags, entry, units, reason] of [
  ["without the premise", [], source, [0, 1, 2], pinned],
  // The `import.meta.url` reader stays pinned under the premise.
  ["for an import.meta.url reader", premise, source, [3], /unit 3 uses import\(\) or import\.meta and must stay/],
  // Code in the module could add `env` to its metadata object.
  [
    "when the module writes import.meta.env",
    premise,
    source.replace(exported, `function setEnv(v) {\n  import.meta.env = v;\n}\n${exported}`),
    [0, 1, 2],
    pinned,
  ],
  [
    "when the module destructures into import.meta.env",
    premise,
    source.replace(exported, `function setEnv(v) {\n  [import.meta.env] = [v];\n}\n${exported}`),
    [0, 1, 2],
    pinned,
  ],
  [
    "when the module updates import.meta.env",
    premise,
    source.replace(exported, `function bump() {\n  import.meta.env++;\n}\n${exported}`),
    [0, 1, 2],
    pinned,
  ],
  [
    "when the module lets import.meta escape",
    premise,
    source.replace(exported, `const meta = () => import.meta;\n${exported}`),
    [0, 1, 2],
    pinned,
  ],
  [
    "when the module deletes import.meta.env",
    premise,
    source.replace(exported, `function clear() {\n  delete import.meta.env;\n}\n${exported}`),
    [0, 1, 2],
    pinned,
  ],
]) {
  test(`import.meta.env readers stay ${name}`, () => {
    const { verdict, out } = run(flags, input(entry), units, 1);
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
  });
}
