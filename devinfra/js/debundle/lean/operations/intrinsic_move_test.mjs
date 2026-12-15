import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// The callback returns through the same call site in both programs. Neither
// the saved handles nor the fresh reads may be reconstructed from the final heap.
const source = `const saved = Uint8Array;
const iterator = [37].values();
const target = iterator;
const savedNext = target.next;
function replace() { return 99; }
function change() { Uint8Array = Uint16Array; target.next = replace; return 11; }
function invoke(callback) { return callback(); }
const reply = invoke(change);
const fresh = Uint8Array;
const freshNext = target.next;
const second = iterator.next();
iterator.next = savedNext;
const first = iterator.next().value;
const oldSize = new saved(1).byteLength;
const newSize = new fresh(1).byteLength;
Uint8Array = saved;
delete iterator.next;
if (reply === 0) throw "unseen";
if (fresh === saved || freshNext === savedNext) throw "stale";
if (fresh !== Uint16Array || freshNext !== replace || saved !== Uint8Array || savedNext !== iterator.next) throw "identity";
if (reply !== 11 || oldSize !== 1 || newSize !== 2 || first !== 37 || second !== 99) throw "calls";
export { saved, savedNext, fresh, freshNext, replace, reply, first, second, oldSize, newSize };
`;

function native(file) {
  const script = `const saved = Uint8Array, next = [].values().next;
    try {
      const api = await import(process.argv[1]);
      console.log(JSON.stringify([api.saved === saved, api.fresh === Uint16Array, api.savedNext === next,
        api.freshNext === api.replace, Uint8Array === saved, [].values().next === next,
        api.reply, api.first, api.second, api.oldSize, api.newSize]));
    } catch (e) { if (typeof e !== "string") throw e; console.log(JSON.stringify(e)); }`;
  return JSON.parse(
    execFileSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
      encoding: "utf8",
    })
  );
}

function split(text, units, status) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "intrinsic-"));
  const file = path.join(root, "entry.mjs");
  const out = path.join(root, "out");
  const config = path.join(root, "deployment.json");
  const log = path.join(root, "log.json");
  writeFileSync(file, text);
  writeFileSync(config, JSON.stringify({ version: 1, profile: "standalone-ecmascript" }));
  writeFileSync(
    log,
    JSON.stringify([
      { source: "entry.mjs", target: "handles.mjs", units },
      { op: "rename", module: "handles.mjs", binding: "saved", to: "byteConstructor" },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, ["--deployment", config, file, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), status === 0);
  if (status) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
  }
  return { file, out, verdict };
}
const units = [0, 1, 2, 3];
const { file, out, verdict } = split(source, units, 0);
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.match(readFileSync(path.join(out, "handles.mjs"), "utf8"), /byteConstructor/);
const expected = [true, true, true, true, true, true, 11, 37, 99, 1, 2];
assert.deepEqual(native(file), expected);
assert.deepEqual(native(path.join(out, "entry.mjs")), expected);
for (const [id, read] of [
  [8, "const fresh = Uint8Array;"],
  [9, "const freshNext = target.next;"],
]) {
  const refused = split(source, [...units, id], 1).verdict.refusal.scheduleFailure;
  assert(refused.crossedUnits.some((u) => u.id === 7));
  const edited = file + "-" + id + ".mjs";
  writeFileSync(edited, source.replace(read, "").replace("const reply", read + "\nconst reply"));
  assert.equal(native(edited), "stale");
}

const throwing = split(source.replace("return 11;", 'throw "callback";'), units, 1);
assert.equal(throwing.verdict.reference.end, "threw");
assert.equal(native(throwing.file), "callback");

const bad = out + "-stale";
cpSync(out, bad, { recursive: true });
const entry = path.join(bad, "entry.mjs");
const emitted = readFileSync(entry, "utf8");
const stale = emitted.replace(/fresh\s*=\s*Uint8Array/, "fresh = byteConstructor");
assert.notEqual(stale, emitted);
writeFileSync(entry, stale);
// Change only an untaken branch. The native run alone cannot detect this.
const other = out + "-unseen";
cpSync(out, other, { recursive: true });
const altered = emitted.replace("unseen", "edited");
assert.notEqual(altered, emitted);
writeFileSync(path.join(other, "entry.mjs"), altered);
assert.deepEqual(native(path.join(other, "entry.mjs")), expected);
execFileSync(process.env.INTRINSIC_MOVE_RUNNER, [file, out, bad, other], { stdio: "inherit" });
