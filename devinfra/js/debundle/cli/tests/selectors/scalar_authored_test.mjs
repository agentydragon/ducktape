import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/cli/scalar_authored");

test("the strict batch publishes the owners and live names chosen by the YAML", async () => {
  const out = process.env.TEST_TMPDIR;
  execFileSync(process.env.SCALAR_AUTHORED, [fixture, out], { stdio: "inherit" });
  const read = async (name) => ({ ...(await import(pathToFileURL(path.join(out, "emitted", name)))) });
  assert.deepEqual(await read("main.mjs"), { result: 14 });
  assert.deepEqual(await read("main/pair.mjs"), { a: 2, c: 9 });
  assert.deepEqual(await read("main/middle.mjs"), { b: 3 });
});

test("refuse a different configured capture before promotion", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "capture-"));
  cpSync(fixture, root, { recursive: true, dereference: true });
  const bytes = readFileSync(path.join(root, "main.js"));
  // Both alternate names exist with identical bytes: only the input identities differ.
  writeFileSync(path.join(root, "other.js"), bytes);
  writeFileSync(path.join(root, "main.mjs"), bytes);
  const refuse = (reason) => {
    const run = spawnSync(process.env.SCALAR_AUTHORED, [root, root], { encoding: "utf8" });
    assert.equal(run.status, 1, run.stderr);
    assert.match(run.stderr, reason);
    assert.equal(existsSync(path.join(root, "emitted")), false);
  };
  const list = path.join(root, "js-files.txt");
  for (const [contents, reason] of [
    ["main.mjs\n", /Expected a \.js path in JS list/],
    ["other.js\n", /expected configured main\.js/],
    ["main.js\tother.js\n", /expected configured main\.js/],
    ["other.js\tmain.js\n", /expected configured main\.js/],
    ["main.js\nother.js\n", /expected exactly one configured source/],
    ["", /expected exactly one configured source/],
    ["missing.js\n", /reading .*missing\.js/],
  ]) {
    writeFileSync(list, contents);
    refuse(reason);
  }
  writeFileSync(list, "main.js\n");
  const config = path.join(root, "config.yaml");
  mkdirSync(path.join(root, "alternate"));
  writeFileSync(path.join(root, "alternate", "main.js"), bytes);
  writeFileSync(config, readFileSync(config, "utf8").replace("root: .,", "root: alternate,"));
  refuse(/unexpected configured source root or list/);
});

test("the selected bytes reach the emitted entry, even when a main.mjs decoy exists", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "selected-"));
  cpSync(fixture, root, { recursive: true, dereference: true });
  const selected = path.join(root, "main.js");
  const original = readFileSync(selected, "utf8");
  writeFileSync(path.join(root, "main.mjs"), original);
  writeFileSync(selected, original.replace("a = 2", "a = 5"));
  execFileSync(process.env.SCALAR_AUTHORED, [root, root], { stdio: "inherit" });
  assert.equal((await import(pathToFileURL(path.join(root, "emitted/main.mjs")))).result, 17);
});
