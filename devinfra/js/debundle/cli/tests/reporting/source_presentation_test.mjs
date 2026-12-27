import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { debundle } from "../../check_move.mjs";

const pristine = 'const seed = 7; function read() { return seed + "seed"; } export { read as value };';
const reference =
  'const initial = 7; function fetchValue() { return initial + "seed"; } export { fetchValue as value };';

function split(suffix = "") {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "presentation-"));
  const entry = path.join(root, "entry.mjs");
  const respelled = path.join(root, "respelled.mjs");
  const modules = path.join(root, "modules");
  const moduleRoot = path.join(modules, "library");
  mkdirSync(moduleRoot, { recursive: true });
  const config = path.join(root, "config.yaml");
  const out = path.join(root, "out");
  writeFileSync(entry, pristine + suffix);
  writeFileSync(respelled, reference);
  writeFileSync(
    path.join(moduleRoot, "reader.yaml"),
    `imports: []
members:
  - name: initial
    selector: { binding: { name: seed, kind: variable_declarator } }
  - name: fetchValue
    selector: { binding: { name: read, kind: function_declaration } }
`
  );
  writeFileSync(path.join(root, "js-files.txt"), "entry.mjs\n");
  writeFileSync(
    config,
    `main_chunk_id: main
inputs: { root: ${JSON.stringify(root)}, js_list_path: ${JSON.stringify(path.join(root, "js-files.txt"))} }
chunks:
  main:
    module_roots: [library]
    unassigned_mode: { kind: inline_in_entry }
    import_order: [reader]
    imports: [{ module: reader }]
host: { builtins: [ecmascript] }
`
  );
  const verdict = debundle(
    ["--renames=on", "--spec-config", config, "--modules-root", modules, "--chunk", "main=entry.mjs", entry, out],
    suffix ? 1 : 0
  );
  assert.equal(verdict.mode, "certified_startup");
  return { entry, respelled, out, verdict };
}

async function observe(file) {
  const api = await import(file);
  assert.deepEqual(Object.keys(api), ["value"]);
  const text = Function.prototype.toString.call(api.value);
  const branch = api.value.name === "fetchValue" && text.includes("return initial") ? "final" : "original";
  return { text, name: api.value.name, result: api.value(), branch };
}

test("reflection follows the accepted spelling with the same public export", async () => {
  const { entry, respelled, out, verdict } = split();
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/reader.mjs"]);
  assert.deepEqual(await observe(entry), {
    text: 'function read() { return seed + "seed"; }',
    name: "read",
    result: "7seed",
    branch: "original",
  });
  const expected = await observe(respelled);
  assert.deepEqual(expected, {
    text: 'function fetchValue() { return initial + "seed"; }',
    name: "fetchValue",
    result: "7seed",
    branch: "final",
  });
  assert.deepEqual(await observe(path.join(out, "entry.mjs")), expected);
});

test("startup reflection still stops before publication", () => {
  const { out, verdict } = split(" Function.prototype.toString.call(read);");
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(
    verdict.reference.reason,
    "unimplemented host function %Function.prototype.toString% (receiver object handle)"
  );
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
