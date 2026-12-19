import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const root = process.env.TEST_TMPDIR;
function write(name, text) {
  const file = path.join(root, name);
  writeFileSync(file, text);
  return file;
}
const entry = write(
  "entry.mjs",
  `let spare = false;
let live = false;
function update(bit) { live = bit; return snapshot; }
function other(bit) { live = bit; return snapshot; }
subscribe(update);
let snapshot = live;
export {live as current, update as send, other, snapshot, spare};`
);
const modules = path.join(root, "modules");
mkdirSync(modules);
const config = write(
  "config.yaml",
  `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
unassigned_mode: {main: {kind: inline_in_entry}}
import_order: {main: [extra, cell]}
chunk_imports: {main: [{module: extra}, {module: cell}]}
`
);
write(
  "modules/extra.yaml",
  `imports: []
members:
  - selector: {binding: {name: spare, kind: variable_declarator}}
`
);
write(
  "modules/cell.yaml",
  `imports: []
members:
  - name: currentValue
    selector: {binding: {name: live, kind: variable_declarator}}
  - selector: {binding: {name: update, kind: function_declaration}}
  - selector: {binding: {name: other, kind: function_declaration}}
  - selector: {binding: {name: snapshot, kind: variable_declarator}}
source_matches:
  - match: "subscribe(update);"
    claim_statement: true
    exact: true
`
);
const registration = { binding: "subscribe", callback: "send", first: true, late: "snapshot" };
function run(label, expected, changes = {}, flags = []) {
  const out = path.join(root, label);
  const settings = write(label + ".json", JSON.stringify({ ...registration, ...changes }));
  const args = [
    "--callback-registration",
    settings,
    "--lower-all",
    "--renames=on",
    ...flags,
    "--spec-config",
    config,
    "--modules-root",
    modules,
    "--chunk",
    "main=entry.mjs",
    entry,
    out,
  ];
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expected, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  if (expected === 1) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  } else {
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.world, "callback-registration");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  }
  return { verdict, out };
}

test("registration retains the exported writer through a batch and its captured cell rename", async () => {
  const { verdict, out } = run("accepted", 0);
  assert.equal(verdict.checks[0].request.moves.length, 2);
  assert.equal(verdict.renames[0].to, "currentValue");
  let saved;
  globalThis.subscribe = (fn) => {
    saved = fn;
    assert.throws(() => fn(true), ReferenceError);
  };
  try {
    const api = await import(pathToFileURL(path.join(out, "entry.mjs")).href);
    assert.equal(api.send, saved);
    assert.notEqual(api.other, saved);
    assert.equal(api.current, true);
    assert.equal(saved(false), true);
    assert.equal(api.current, false);
    assert.equal(api.snapshot, true);
  } finally {
    delete globalThis.subscribe;
  }
});

test("a same-body substitute is not the registered export", () => {
  assert.match(run("wrong", 1, { callback: "other" }).verdict.reason, /not the configured export/);
});

test("pin the accepted owner and rename IDs before publication", () => {
  const flags = ["--keep-going"];
  assert.deepEqual(run("kept", 0, { accepted: [1, 2, 3] }, flags).verdict.accepted, [1, 2, 3]);
  assert.match(run("lost", 1, { accepted: [1, 2] }, flags).verdict.reason, /accepted callback IDs/);
  assert.match(run("unpinned", 1, {}, flags).verdict.reason, /pinned/);
});

test("registration cannot bypass certification or combine worlds", () => {
  run("preview", 1, {}, ["--placement-only"]);
  run("world", 1, {}, ["--host-promise", "ecmascript"]);
  run("propagate", 1, { propagate: true });
  run("second", 1, { second: "another" });
  run("compilation", 1, {}, ["--reference-string-compilation"]);
});

test("a refused earlier edit leaves a hole in the required pin", () => {
  // Attempting to rename spare to live collides with the original declaration.
  write(
    "modules/extra.yaml",
    `imports: []
members:
  - name: live
    selector: {binding: {name: spare, kind: variable_declarator}}
`
  );
  const flags = ["--keep-going"];
  const { verdict } = run("partial", 2, { accepted: [1, 2, 4] }, flags);
  assert.deepEqual(verdict.accepted, [1, 2, 4]);
  assert.deepEqual(
    verdict.refused.map((r) => [r.operation, r.category]),
    [[3, "collision"]]
  );
  assert.match(run("compressed", 1, { accepted: [1, 2, 3] }, flags).verdict.reason, /accepted callback IDs/);
});
