import assert from "node:assert/strict";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { ecmascriptPromises, reportedHostPromises } from "../../host_promise_expectations.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "import_meta_env");
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");

function input(entry) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "import-meta-env-"));
  writeFileSync(path.join(dir, "entry.mjs"), entry);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(dir, "consumer.mjs"));
  return dir;
}

function run(host, dir, members, expectedExit) {
  const authored = writePublicationSpec(dir, {
    host,
    chunks: [
      { id: "main", file: "entry.mjs", roots: [], importOrder: ["vanilla"], imports: [moduleImport("vanilla")] },
    ],
    modules: [{ name: "vanilla", members, imports: [] }],
  });
  const out = path.join(dir, "out");
  const verdict = debundle(["--placement-only", ...authored.args(out)], expectedExit);
  return { verdict, out };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture reads import.meta.env as undefined in Node", () => {
  assert.deepEqual(original, { output: "atom1:counter atom2 true true\n", exports: {} });
});

for (const [name, host, promises] of [
  ["the promise alone", { import_meta: { env: "absent" } }, [{ id: "import_meta_absent_env", impliedBy: null }]],
  [
    "the promise beside ecmascript",
    { builtins: ["ecmascript"], import_meta: { env: "absent" } },
    [...ecmascriptPromises, { id: "import_meta_absent_env", impliedBy: null }],
  ],
]) {
  test(`import.meta.env readers move under ${name}`, () => {
    const dir = input(source);
    const { verdict, out } = run(host, dir, ["keyCount", "atom", "devStore"], 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/vanilla.mjs"]);
    assert.deepEqual(reportedHostPromises(verdict), promises);
    assert.match(readFileSync(path.join(out, "main/vanilla.mjs"), "utf8"), /import\.meta\.env/);
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

const pinned = /uses import\(\) or import\.meta and must stay/;
const exported = "export { atom, devStore, url };";

for (const [name, host, entry, members, reason] of [
  ["without the promise", undefined, source, ["keyCount", "atom", "devStore"], pinned],
  ["for an import.meta.url reader", { import_meta: { env: "absent" } }, source, ["url"], pinned],
  [
    "when the module writes import.meta.env",
    { import_meta: { env: "absent" } },
    source.replace(exported, `function setEnv(v) {\n  import.meta.env = v;\n}\n${exported}`),
    ["keyCount", "atom", "devStore"],
    pinned,
  ],
  [
    "when the module destructures into import.meta.env",
    { import_meta: { env: "absent" } },
    source.replace(exported, `function setEnv(v) {\n  [import.meta.env] = [v];\n}\n${exported}`),
    ["keyCount", "atom", "devStore"],
    pinned,
  ],
  [
    "when the module updates import.meta.env",
    { import_meta: { env: "absent" } },
    source.replace(exported, `function bump() {\n  import.meta.env++;\n}\n${exported}`),
    ["keyCount", "atom", "devStore"],
    pinned,
  ],
  [
    "when the module lets import.meta escape",
    { import_meta: { env: "absent" } },
    source.replace(exported, `const meta = () => import.meta;\n${exported}`),
    ["keyCount", "atom", "devStore"],
    pinned,
  ],
  [
    "when the module deletes import.meta.env",
    { import_meta: { env: "absent" } },
    source.replace(exported, `function clear() {\n  delete import.meta.env;\n}\n${exported}`),
    ["keyCount", "atom", "devStore"],
    pinned,
  ],
]) {
  test(`import.meta.env readers stay ${name}`, () => {
    const { verdict, out } = run(host, input(entry), members, 1);
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
  });
}
