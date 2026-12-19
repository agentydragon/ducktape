import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const source = `let flag = false;
let spare = false;
function update(bit) { flag = bit; return snapshot; }
function other(bit) { flag = bit; return snapshot; }
listen(update);
let snapshot = flag;
confirm(update);
export { flag as current, update as send, update as alias, other, snapshot };`;
const single = { binding: "listen", callback: "alias", first: true, late: "snapshot" };
const caught = { ...single, second: "confirm" };
const propagated = { ...caught, propagate: true };

const child = { source: "entry.mjs", target: "cells.mjs", units: [0, 1, 2, 3, 4, 5, 6], importOrder: [] };
const move = { ...child, imports: { "entry.mjs": ["cells.mjs"] } };
const rename = { op: "rename", module: "cells.mjs", binding: "flag", to: "changed" };

function run(label, spec, { text = source, reason, flags = [], requests = [move, rename], status = 0 } = {}) {
  const dir = path.join(process.env.TEST_TMPDIR, label);
  mkdirSync(dir);
  const entry = path.join(dir, "entry.mjs");
  const out = path.join(dir, "out");
  const log = path.join(dir, "moves.json");
  const settings = path.join(dir, "registration.json");
  writeFileSync(entry, text);
  writeFileSync(settings, JSON.stringify(spec));
  writeFileSync(log, JSON.stringify(requests));
  const args = ["--callback-registration", settings, ...flags, entry, log, out];
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.equal(result.status, reason ? 1 : status, label + ": " + result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  if (reason) {
    assert.match(verdict.reason, reason);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  } else {
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  }
  return { entry, out, verdict };
}

async function observe(file, propagate, guarded = false) {
  const calls = [];
  let retained;
  let failure;
  let atCatch;
  globalThis.listen = function (fn) {
    assert.equal(this, undefined);
    calls.push("listen");
    retained = fn;
    try {
      fn(true);
    } catch (error) {
      failure = error;
      if (propagate) throw error;
    }
  };
  globalThis.confirm = function (fn) {
    assert.equal(this, undefined);
    assert.equal(fn, retained);
    calls.push("confirm");
  };
  try {
    const pending = import(pathToFileURL(file));
    if (propagate) {
      await assert.rejects(pending, (error) => error === failure);
      assert.deepEqual(calls, ["listen"]);
    } else {
      const ns = await pending;
      assert.deepEqual(calls, ["listen", "confirm"]);
      assert.equal(ns.alias, retained);
      assert.equal(ns.send, retained);
      assert.notEqual(ns.other, retained);
      assert.equal(retained.name, "update");
      assert.equal(ns.current, true);
      assert.equal(ns.snapshot, true);
      assert.equal(retained(false), true);
      assert.equal(ns.current, false);
      if (guarded) {
        assert.throws(
          () => retained("halt"),
          (reason) => reason === "halt"
        );
        atCatch = ns.current;
        assert.equal(ns.alias, retained);
        assert.deepEqual(
          [true, false].map((bit) => [retained(bit), ns.current]),
          [
            [true, true],
            [true, false],
          ]
        );
      }
      assert.equal(ns.snapshot, true);
    }
    assert.ok(failure instanceof ReferenceError);
    assert.match(failure.message, /snapshot/);
    return atCatch;
  } finally {
    delete globalThis.listen;
    delete globalThis.confirm;
  }
}

const normal = run("caught", caught);
assert.deepEqual(normal.verdict.callbackRegistration, caught);
assert.equal(normal.verdict.reference.end, "normal");
assert.match(readFileSync(path.join(normal.out, "cells.mjs"), "utf8"), /changed = bit/);
await observe(normal.entry, false);
await observe(path.join(normal.out, "entry.mjs"), false);

// Both spellings supply the same singleton batch, including the source row.
const batch = [{ op: "batch", moves: [child], imports: move.imports }, rename];
const atomic = run("atomic-batch", caught, { requests: batch });
await observe(path.join(atomic.out, "entry.mjs"), false);
const pinnedBatch = run(
  "pinned-singleton",
  { ...caught, accepted: [1, 2] },
  {
    requests: batch,
    flags: ["--keep-going"],
  }
);
assert.deepEqual(pinnedBatch.verdict.accepted, [1, 2]);
await observe(path.join(pinnedBatch.out, "entry.mjs"), false);

// Even the correct two log positions cannot hide a second move in the batch.
const extra = { source: "entry.mjs", target: "extra.mjs", units: [8], importOrder: [] };
const refusedBatch = run(
  "pinned-two-moves",
  { ...caught, accepted: [1, 2] },
  {
    text: source + "\nconst extra = false;",
    requests: [{ op: "batch", moves: [child, extra], imports: { "entry.mjs": ["cells.mjs", "extra.mjs"] } }, rename],
    flags: ["--keep-going"],
    reason: /accepted callback log must be one move followed by one rename/,
  }
);
assert.deepEqual(refusedBatch.verdict.accepted, [1, 2]);
assert.equal(refusedBatch.verdict.reference, undefined);

const rejected = run("propagated", propagated, { reason: /uncaught engine error/ });
assert.deepEqual(rejected.verdict.callbackRegistration, propagated);
assert.equal(rejected.verdict.reference.cause, "engine-error");
assert.equal(rejected.verdict.reference.position, 4);
await observe(rejected.entry, true);

// Equal code and the same live cell do not give the two functions the same
// identity. Even the skipped call must be validated before startup.
for (const spec of [caught, propagated]) {
  const different = run("different-" + Boolean(spec.propagate), spec, {
    text: source.replace("confirm(update)", "confirm(other)"),
    reason: /different confirmation argument/,
  });
  if (spec.propagate) await observe(different.entry, true);
}
run("wrong-host", propagated, {
  text: source.replace("confirm(update)", "elsewhere(update)"),
  reason: /unexpected confirmation host/,
});
run("empty-second", { ...caught, second: "" }, { reason: /empty callback registration field second/ });
run("legacy", single, { reason: /expected registration followed by a lexical copy/ });
const refused = run("depth", caught, { flags: ["--max-import-depth", "1"], reason: /output import depth 2 exceeds/ });
assert.equal(refused.verdict.reference.end, "normal");

// Operation 2 cannot bind the same name as the private scalar. Only 1 and 3
// may determine the printed files and the callback's linked addresses.
const collision = { ...rename, to: "spare" };
const requests = [move, collision, rename];
const replay = { flags: ["--keep-going"], requests };
const pinned = { ...caught, accepted: [1, 3] };
const partial = run("partial", pinned, { ...replay, status: 2 });
assert.equal(partial.verdict.status, "partial");
assert.equal(partial.verdict.mode, "certified-startup");
assert.deepEqual(partial.verdict.accepted, [1, 3]);
assert.equal(partial.verdict.refused.length, 1);
const [dropped] = partial.verdict.refused;
assert.equal(dropped.operation, 2);
assert.deepEqual(dropped.request, collision);
assert.match(dropped.reason, /spare.*already names a binding/);
for (const file of ["entry.mjs", "cells.mjs"]) {
  assert.equal(readFileSync(path.join(partial.out, file), "utf8"), readFileSync(path.join(normal.out, file), "utf8"));
}
await observe(path.join(partial.out, "entry.mjs"), false);

// After confirmation, only the live value at the catch distinguishes a
// writer that assigns the string before throwing it. Fresh calls erase it.
const guarded = source.replace("update(bit) {", 'update(bit) { if (typeof bit === "string") throw bit;');
const confirmed = run("guarded", pinned, { ...replay, text: guarded, status: 2 });
assert.deepEqual(confirmed.verdict.accepted, [1, 3]);
assert.equal(await observe(confirmed.entry, false, true), false);
assert.equal(await observe(path.join(confirmed.out, "entry.mjs"), false, true), false);
const assigns = run("assigns-before-throw", caught, {
  text: guarded.replace("throw bit;", "{ flag = bit; throw bit; }"),
  reason: /unexpected callback body/,
});
assert.equal(await observe(assigns.entry, false, true), "halt");

const stopped = run(
  "partial-propagated",
  { ...pinned, propagate: true },
  { ...replay, reason: /uncaught engine error/ }
);
assert.deepEqual(stopped.verdict.accepted, [1, 3]);
assert.deepEqual(stopped.verdict.refused, [dropped]);
assert.equal(stopped.verdict.reference.cause, "engine-error");
await observe(stopped.entry, true);

// [1, 2] also has the right operation kinds but selects the wrong rename.
for (const accepted of [
  [1, 2],
  [1, 2, 3],
]) {
  const claimed = run(
    "claim-" + accepted.join("-"),
    { ...pinned, accepted },
    {
      ...replay,
      reason: /callback accepted IDs differ from the checked operation log/,
    }
  );
  assert.deepEqual(claimed.verdict.accepted, [1, 3]);
  assert.deepEqual(claimed.verdict.refused, [dropped]);
  assert.equal(claimed.verdict.reference, undefined);
}
run(
  "partial-skipped",
  { ...pinned, propagate: true },
  {
    ...replay,
    text: source.replace("confirm(update)", "confirm(other)"),
    reason: /different confirmation argument/,
  }
);

const changedName = run("partial-observable", pinned, {
  ...replay,
  requests: [move, collision, { ...rename, binding: "update" }],
  reason: /^(renamed declaration does not own the export|callback accepted IDs differ from the checked operation log)$/,
});
if (changedName.verdict.accepted.length === 1) {
  // A checker with an observable-name guard rejects the rename before registration.
  assert.deepEqual(changedName.verdict.accepted, [1]);
  const [, refusal] = changedName.verdict.refused;
  assert.equal(refusal.operation, 3);
  assert.match(refusal.reason, /update.*supplies the observable name/);
} else {
  assert.deepEqual(changedName.verdict.accepted, [1, 3]);
  assert.equal(changedName.verdict.reason, "renamed declaration does not own the export");
}
