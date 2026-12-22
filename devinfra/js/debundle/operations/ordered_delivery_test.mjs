import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = process.env.TEST_TMPDIR;
const source = `let flag = false;
let spare = false;
function update(bit) { flag = bit; return snapshot; }
function other(bit) { flag = bit; return snapshot; }
listen(update);
let snapshot = flag;
export { flag as current, update as send, update as alias, other, snapshot };`;
const settings = path.join(root, "registration.json");
writeFileSync(settings, JSON.stringify({ binding: "listen", callback: "alias", first: true, late: "snapshot" }));

function check(label, text, { binding = "flag", flags = [], reason } = {}) {
  const dir = path.join(root, label);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  const out = path.join(dir, "out");
  const log = path.join(dir, "moves.json");
  writeFileSync(entry, text);
  writeFileSync(
    log,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "cells.mjs",
        units: [0, 1, 2, 3, 4, 5],
        importOrder: [],
        imports: { "entry.mjs": ["cells.mjs"] },
      },
      { op: "rename", module: "cells.mjs", binding, to: "changed" },
    ])
  );
  const args = ["--callback-registration", settings, ...flags, entry, log, out];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.equal(run.status, reason ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  if (reason) {
    if (typeof reason === "function") reason(verdict);
    else assert.match(verdict.reason, reason);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  } else {
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal(verdict.guarantee, "all-outcomes");
  }
  return { entry, out, verdict };
}

async function observe(file) {
  let retained;
  globalThis.listen = function (fn) {
    assert.equal(this, undefined);
    assert.equal(retained, undefined);
    retained = fn;
    assert.throws(() => fn(true), { name: "ReferenceError", message: /snapshot/ });
  };
  try {
    const entry = await import(pathToFileURL(file));
    assert.equal(entry.alias, retained);
    assert.equal(entry.send, retained);
    assert.notEqual(entry.other, retained);
    const name = retained.name;
    assert.equal(entry.current, true);
    assert.equal(entry.snapshot, true);
    const writes = [true, false, true].map((bit) => {
      assert.equal(retained(bit), true);
      assert.equal(entry.snapshot, true);
      assert.equal(entry.alias, retained);
      return entry.current;
    });
    return { name, writes };
  } finally {
    delete globalThis.listen;
  }
}

const { entry, out } = check("accepted", source);
const expected = { name: "update", writes: [true, false, true] };
assert.deepEqual(await observe(entry), expected);
assert.deepEqual(await observe(path.join(out, "entry.mjs")), expected);
assert.match(readFileSync(path.join(out, "cells.mjs"), "utf8"), /changed = bit/);

// Startup, every return and the final export agree. Only the middle write differs.
const constant = check("ignores-input", source.replace("flag = bit", "flag = true"), {
  reason: /unexpected callback body/,
});
assert.deepEqual(await observe(constant.entry), { name: "update", writes: [true, true, true] });

// A same-valued export is not a witness for the renamed cell.
check("rebound", source.replace("flag as current", "spare as current"), { reason: /unpublished copy source/ });
check("different-writer", source.replace("listen(update)", "listen(other)"), {
  reason: /argument is not the configured export/,
});
check("different-write", source.replace("flag = bit", "spare = bit"), { reason: /unexpected callback body/ });
// A private scalar passes the name guard but must own the live export.
function wrongOwner(verdict) {
  assert.equal(verdict.refusal, undefined);
  assert.equal(verdict.reason, "renamed declaration does not own the export");
}
check("wrong-private-rename", source, { binding: "spare", reason: wrongOwner });

// The observable-name guard can reject the rename before callback validation.
check("observable-name", source, {
  binding: "update",
  reason(verdict) {
    const { refusal } = verdict;
    if (refusal === undefined) return wrongOwner(verdict);
    assert.equal(refusal.operation, 2);
    assert.equal(
      refusal.reason,
      "`update` supplies the observable name of a function or class; cannot certify a change to `changed`"
    );
  },
});
// Changing only the observable function name preserves every write.
const renamed = path.join(root, "renamed.mjs");
writeFileSync(renamed, source.replaceAll("update", "changed"));
assert.deepEqual(await observe(renamed), { ...expected, name: "changed" });

// Registration completes normally before the two-module layout fails the
// publication depth limit. Neither the certificate nor the directory survives.
const refused = check("too-deep", source, {
  flags: ["--max-import-depth", "1"],
  reason: /output import depth 2 exceeds/,
});
assert.equal(refused.verdict.reference.end, "normal");
