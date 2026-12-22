import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/d1_denial");
const entry = "entry.mjs";
const input = readFileSync(path.join(fixture, entry), "utf8");

function workspace() {
  return mkdtempSync(path.join(process.env.TEST_TMPDIR, "denial-"));
}

function split(source, preview) {
  const root = workspace();
  const out = path.join(root, "out");
  writeFileSync(path.join(root, entry), source);
  const args = [
    ...(preview ? ["--placement-only"] : []),
    "--lower-all",
    "--renames=on",
    "--spec-config",
    path.join(fixture, "config.yaml"),
    "--modules-root",
    path.join(fixture, "modules"),
    "--chunk",
    "main=entry.mjs",
    path.join(root, entry),
    out,
  ];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.signal, null, run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.guarantee, "all-outcomes");
  const [batch, rename] = verdict.checks.map(({ request }) => request);
  assert.equal(batch.op, "batch");
  assert.deepEqual(
    batch.moves.map(({ target, units }) => [target, units]),
    [
      ["main/values.mjs", [0, 2]],
      ["main/cell.mjs", [1, 3]],
    ]
  );
  assert.deepEqual(rename, { op: "rename", module: "main/cell.mjs", binding: "receive", to: "deliver" });
  return { out, verdict, status: run.status };
}

function closed(granted) {
  return (
    input +
    `
var saved, observed;
function register(fn) { saved = fn; }
function decide(value) { saved(value); return ${granted}; }
function report(value) { observed = value; }
export { observed };
`
  );
}

for (const granted of [true, false]) {
  test(`certify top-level registration and suspended read on ${granted ? "grant" : "denial"}`, async () => {
    const { out, verdict, status } = split(closed(granted), false);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const ns = await import(pathToFileURL(path.join(out, entry)));
    await ns.watch;
    assert.equal(ns.current, granted ? 7 : 2);
    assert.equal(ns.observed, ns.current);
  });
}

for (const write of [
  "receive(deny + 0)",
  "for (let i = 0; i < 1; ++i) receive(deny)",
  "for (const value of [deny]) receive(value)",
]) {
  test(`the queued read sees the write through ${write} in the changed scope`, async () => {
    const source = closed(false).replace("receive(deny)", write);
    const { out, verdict, status } = split(source, false);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const ns = await import(pathToFileURL(path.join(out, entry)));
    await ns.watch;
    assert.equal(ns.current, 2);
    assert.equal(ns.observed, ns.current);
  });
}

test("for-of refuses an unanswered host binding for the iterable", () => {
  const source = closed(false).replace("receive(deny)", "for (const value of denialValues) receive(value)");
  const { out, verdict, status } = split(source, false);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "denialValues" });
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

// Import each complete graph from a fresh directory. A query on the entry
// alone would reuse the writer and its captured binding across trials.
async function exercise(root, reply, expected) {
  const dir = workspace();
  const emitted = root !== fixture;
  const files = [entry];
  if (emitted) {
    mkdirSync(path.join(dir, "main"));
    files.push("main/values.mjs", "main/cell.mjs");
  }
  for (const name of files) copyFileSync(path.join(root, name), path.join(dir, name));
  const events = [];
  let saved;
  globalThis.register = (fn) => {
    saved = fn;
    events.push("register");
  };
  globalThis.decide = (value) => {
    events.push(["decide", value]);
    events.push(["callback", saved(value)], reply);
    if (reply === "throw") throw "refused";
    return reply === "grant";
  };
  globalThis.report = (value) => {
    events.push(["report", value]);
  };
  try {
    const evaluation = import(pathToFileURL(path.join(dir, entry)));
    if (reply === "throw") {
      await assert.rejects(evaluation, (reason) => reason === "refused");
      // The failed entry has no namespace, but its completed dependency does.
      if (emitted) {
        const cell = await import(pathToFileURL(path.join(dir, "main/cell.mjs")));
        assert.equal(cell.deliver, saved);
        assert.equal(cell.live, expected);
      }
    } else {
      const ns = await evaluation;
      assert.ok(Object.hasOwn(ns, "registered"));
      assert.ok(ns.watch instanceof Promise);
      assert.equal(ns.registered, undefined);
      assert.equal(await ns.watch, undefined);
      assert.equal(ns.send, saved);
      assert.equal(ns.current, expected);
      assert.equal(saved(11), 11);
      assert.equal(ns.current, 11);
    }
    assert.equal(saved.name, emitted ? "deliver" : "receive");
    assert.deepEqual(events, ["register", ["decide", 7], ["callback", 7], reply, ["report", expected]]);
  } finally {
    delete globalThis.register;
    delete globalThis.decide;
    delete globalThis.report;
  }
}

function preview(source) {
  const { out, verdict, status } = split(source, true);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.certificateStartup, undefined);
  return out;
}

test("the later denial alone changes the live alias and the queued observation", async () => {
  // The default reference world cannot answer this fixture's open host.
  const strict = split(input, false);
  assert.equal(strict.status, 1, JSON.stringify(strict.verdict));
  assert.deepEqual(strict.verdict.reference.unansweredHostRef, { kind: "binding", name: "register" });
  assert.equal(strict.verdict.certificateStartup, undefined);
  assert.equal(existsSync(strict.out), false);

  const emitted = preview(input);
  const mutant = preview(input.replace("receive(deny)", "receive(grant)"));
  for (const reply of ["grant", "deny", "throw"]) {
    const expected = reply === "deny" ? 2 : 7;
    await exercise(fixture, reply, expected);
    await exercise(emitted, reply, expected);
    await exercise(mutant, reply, 7);
  }
  // Independently parse the physical files and check the finite reply domain.
  execFileSync(process.env.D1_DENIAL, [fixture, emitted, mutant]);
});
