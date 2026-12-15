import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("standalone selectors keep both duplicate claims refused, and publish the surviving alias", async () => {
  const dir = process.env.TEST_TMPDIR;
  const modules = path.join(dir, "modules");
  mkdirSync(modules);
  function write(name, text) {
    const file = path.join(dir, name);
    writeFileSync(file, text);
    return file;
  }
  const entry = write(
    "entry.mjs",
    `
    const a = 3;
    const b = 4;
    function render() {return a + b;}
    export {render as read};
  `
  );
  const config = write(
    "config.yaml",
    `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [values, api]}
`
  );
  write(
    "modules/values.yaml",
    `members:
  - name: number
    selector: {binding: {name: a, kind: variable_declarator}}
  - name: number
    selector: {binding: {name: b, kind: variable_declarator}}
`
  );
  write(
    "modules/api.yaml",
    `members:
  - name: display
    selector: {binding: {name: render, kind: function_declaration}}
`
  );
  const deployment = write("deployment.json", JSON.stringify({ version: 1, profile: "standalone-ecmascript" }));
  async function run(name, expected, flags) {
    const out = path.join(dir, name);
    const result = spawnSync(
      process.env.OPERATIONS,
      [
        "--deployment",
        deployment,
        "--lower-all",
        ...flags,
        "--spec-config",
        config,
        "--modules-root",
        modules,
        "--chunk",
        "main=entry.mjs",
        entry,
        out,
      ],
      { encoding: "utf8" }
    );
    assert.ifError(result.error);
    assert.equal(result.status, expected, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    if (expected === 1) {
      assert.equal(existsSync(out), false);
      assert.equal(verdict.certificateStartup, undefined);
      return verdict;
    }
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const { read } = await import(pathToFileURL(path.join(out, "entry.mjs")).href);
    assert.equal(read(), 7);
    assert.equal(read.name, name === "partial" ? "display" : "render");
    return verdict;
  }
  const strict = await run("strict", 1, ["--renames=on"]);
  assert.match(strict.reason, /number/);
  await run("disabled", 0, ["--renames=off"]);
  const partial = await run("partial", 2, ["--keep-going", "--renames=on"]);
  assert.deepEqual(
    partial.refused.map((r) => r.request.binding),
    ["a", "b"]
  );
  assert.deepEqual(
    partial.renames.map((r) => r.binding),
    ["render"]
  );
});
