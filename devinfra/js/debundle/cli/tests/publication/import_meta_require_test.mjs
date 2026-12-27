import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { debundle } from "../../check_move.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/import_meta_require");
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");

function move(entry, members, options = {}) {
  const host = Object.hasOwn(options, "host") ? options.host : { import_meta: { require: "same_in_every_module" } };
  const { target = "lib/loads", expected = 0 } = options;
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "import-meta-require-"));
  const input = path.join(dir, "entry.mjs");
  writeFileSync(input, entry);
  const authored = writePublicationSpec(dir, {
    host,
    chunks: [{ id: "main", file: "entry.mjs", roots: [], importOrder: [target], imports: [moduleImport(target)] }],
    modules: [{ name: target, members, imports: [] }],
  });
  const out = path.join(dir, "out");
  const verdict = debundle(["--equivalence-only", ...authored.args(out)], expected);
  return { input, out, verdict };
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
  const { input, out, verdict } = move(source, ["first", "second"]);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(
    verdict.hostPromises.map(({ id }) => id),
    ["import_meta_absolute_require"]
  );
  assert.match(
    readFileSync(path.join(out, "main/lib/loads.mjs"), "utf8"),
    /import\.meta\.require\("\/assets\/second\.js"\)/
  );
  const original = observe(input);
  assert.deepEqual(original.log, ["/assets/first.js", "/assets/second.js"]);
  assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
});

const pinned = /uses import\(\) or import\.meta and must stay/;
const beside = (code) => source + code + "\n";

for (const [name, entry, members, reason, options] of [
  ["without the promise", source, ["first", "second"], pinned, { host: undefined }],
  ["with a relative path", source, ["nearby"], pinned],
  ["with a computed path", source, ["chosen"], pinned],
  ["when the function itself escapes", source, ["loader"], pinned],
  [
    "when the module replaces the function",
    beside("function patch(f) { import.meta.require = f; }"),
    ["first", "second"],
    pinned,
  ],
  ["when the module lets import.meta escape", beside("const meta = () => import.meta;"), ["first", "second"], pinned],
  [
    "when the new module would take the loaded path",
    source.replace("/assets/second.js", "/assets/main/lib/second.mjs"),
    ["second"],
    /`main\/lib\/second\.mjs` is requested/,
    { host: { import_meta: { require: "same_in_every_module" }, root_url: "/assets/" }, target: "lib/second" },
  ],
]) {
  test(`import.meta.require calls stay ${name}`, () => {
    const { verdict } = move(entry, members, { ...options, expected: 1 });
    assert.match(verdict.reason, reason);
  });
}

test("a load does not move ahead of an unknown call", () => {
  const { verdict } = move("start();\n" + source, ["first"], { expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(verdict.refusal.scheduleFailure.why, "order");
});
