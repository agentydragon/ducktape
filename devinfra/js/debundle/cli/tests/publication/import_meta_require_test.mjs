import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { hostFlags } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/import_meta_require");
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");
const promise = hostFlags({ import_meta: { require: "same_in_every_module" } });

function move(entry, units, { flags = promise, target = "lib/loads.mjs", expected = 0 } = {}) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "import-meta-require-"));
  const input = path.join(dir, "entry.mjs");
  writeFileSync(input, entry);
  const operations = path.join(dir, "operations.json");
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target, units, importOrder: [], imports: { "entry.mjs": [target] } }])
  );
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.DEBUNDLE, ["--equivalence-only", ...flags, input, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expected, result.stdout + result.stderr);
  assert.equal(existsSync(out), expected === 0);
  return { input, out, verdict: JSON.parse(result.stdout) };
}

function observe(entry) {
  const result = spawnSync(
    process.execPath,
    ["--experimental-vm-modules", "--no-warnings", path.join(fixture, "run.mjs"), entry],
    { encoding: "utf8" }
  );
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

test("calls with an absolute path move to another directory under the promise", () => {
  const { input, out, verdict } = move(source, [0, 1]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(
    verdict.hostPromises.map(({ id }) => id),
    ["import-meta-absolute-require"]
  );
  assert.match(
    readFileSync(path.join(out, "lib/loads.mjs"), "utf8"),
    /import\.meta\.require\("\/assets\/second\.js"\)/
  );
  const original = observe(input);
  assert.deepEqual(original.log, ["/assets/first.js", "/assets/second.js"]);
  assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
});

const pinned = (unit) => new RegExp(`unit ${unit} uses import\\(\\) or import\\.meta and must stay`);
const beside = (code) => source + code + "\n";

for (const [name, entry, units, reason, options] of [
  ["without the promise", source, [0, 1], pinned(0), { flags: [] }],
  ["with a relative path", source, [2], pinned(2)],
  ["with a computed path", source, [3], pinned(3)],
  ["when the function itself escapes", source, [4], pinned(4)],
  [
    "when the module replaces the function",
    beside("function patch(f) { import.meta.require = f; }"),
    [0, 1],
    pinned(0),
  ],
  ["when the module lets import.meta escape", beside("const meta = () => import.meta;"), [0, 1], pinned(0)],
  [
    "when the new module would take the loaded path",
    source.replace("/assets/second.js", "/assets/lib/second.mjs"),
    [1],
    /`lib\/second\.mjs` is requested/,
    {
      flags: hostFlags({ import_meta: { require: "same_in_every_module" }, root_url: "/assets/" }),
      target: "lib/second.mjs",
    },
  ],
]) {
  test(`import.meta.require calls stay ${name}`, () => {
    const { verdict } = move(entry, units, { ...options, expected: 1 });
    assert.match(verdict.reason, reason);
  });
}

test("a load does not move ahead of an unknown call", () => {
  const { verdict } = move("start();\n" + source, [1], { expected: 1 });
  assert.equal(verdict.refusal.scheduleFailure.why, "order");
});
