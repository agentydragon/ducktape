import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/d1_native_reentry");
const entry = "entry.mjs";
const source = readFileSync(path.join(fixture, entry), "utf8");
const workspace = () => mkdtempSync(path.join(process.env.TEST_TMPDIR, "reentry-"));

function split(text, mode) {
  const root = workspace();
  const out = path.join(root, "out");
  writeFileSync(path.join(root, entry), text);
  const run = spawnSync(
    process.env.OPERATIONS,
    [
      ...(mode === "placement-only" ? ["--placement-only"] : []),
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
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, mode === "rejected" ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  const [batch, rename] = verdict.checks.map((c) => c.request);
  assert.equal(batch.op, "batch");
  assert.deepEqual(
    batch.moves.map((m) => [m.target, m.units]),
    [
      ["main/tokens.mjs", [0, 2, 4]],
      ["main/slot.mjs", [1, 3]],
    ]
  );
  assert.deepEqual(rename, { op: "rename", module: "main/slot.mjs", binding: "write", to: "publish" });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(existsSync(out), mode !== "rejected");
  if (mode === "rejected") {
    assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "register" });
  } else {
    assert.equal(verdict.mode, mode);
  }
  if (mode === "certified-startup") assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  else assert.equal(verdict.certificateStartup, undefined);
  return { root, out };
}

function closed(grant) {
  return (
    source +
    `
var saved, before, after;
function register(fn) { saved = fn; }
function decide(token) { saved(token); return ${grant}; }
function retry(token) { return saved(token); }
function report(token) { if (!before) before = token; else after = token; }
export { saved, before, after };
`
  );
}
for (const grant of [true, false])
  test("closed repeated writer, grant=" + grant, async () => {
    const { root, out } = split(closed(grant), "certified-startup");
    for (const dir of [root, out]) {
      const ns = await import(pathToFileURL(path.join(dir, entry)));
      assert.equal(await ns.watch, 7);
      assert.equal(ns.saved, ns.send);
      assert.equal(ns.before, grant ? ns.first : ns.denied);
      assert.equal(ns.after, ns.last);
      assert.equal(ns.current, ns.last);
      assert.equal(ns.mirror, ns.last);
    }
  });

// Link a fresh module graph per trial. The VM namespace lets the host read
// both public aliases inside the queued callback, even if evaluation threw.
async function exercise(root, reply, faulty) {
  const events = [];
  let saved;
  let ns;
  const before = reply === "deny" && !faulty ? "denied" : "first";
  const check = (token) => {
    assert.equal(saved, ns.send);
    assert.equal(ns.mirror, token);
    assert.equal(ns.current, token);
  };
  const context = vm.createContext({
    register(fn) {
      saved = fn;
      events.push("register");
    },
    decide(token) {
      assert.equal(token, ns.first);
      events.push(["decide", saved(token)], reply);
      check(token);
      if (reply === "refuse") throw "refused";
      return reply === "grant";
    },
    report(token) {
      check(token);
      const name = ["first", "denied", "last"].find((name) => ns[name] === token);
      events.push(["report", name, token()]);
    },
    retry(token) {
      check(ns[before]);
      assert.equal(token, ns.last);
      const returned = saved(token);
      check(ns.last);
      events.push(["retry", returned]);
      return returned;
    },
  });
  const modules = new Map();
  function load(file) {
    if (!modules.has(file)) {
      const code = readFileSync(file, "utf8");
      modules.set(file, new vm.SourceTextModule(code, { identifier: file, context }));
    }
    return modules.get(file);
  }
  const record = load(path.join(root, entry));
  await record.link((spec, owner) => load(path.resolve(path.dirname(owner.identifier), spec)));
  ns = record.namespace;
  const evaluation = record.evaluate();
  // No microtask checkpoint has run at this synchronous boundary.
  assert.deepEqual(events, ["register", ["decide", 7], reply]);
  check(ns[before]);
  if (reply === "refuse") await assert.rejects(evaluation, (reason) => reason === "refused");
  else await evaluation;
  assert.equal(await ns.watch, 7);
  check(ns.last);
  assert.equal(new Set([ns.first, ns.denied, ns.last]).size, 3);
  assert.deepEqual(events, [
    "register",
    ["decide", 7],
    reply,
    ["report", before, 7],
    ["retry", 7],
    ["report", "last", 7],
  ]);
  return events;
}

test("only a denial distinguishes the first report before reentry overwrites it", async () => {
  split(source, "rejected");
  const good = split(source, "placement-only");
  const bad = split(source.replace("write(denied)", "write(first)"), "placement-only");
  for (const reply of ["grant", "deny", "refuse"]) {
    const left = await exercise(good.root, reply, false);
    assert.deepEqual(await exercise(good.out, reply, false), left);
    const right = await exercise(bad.root, reply, true);
    assert.deepEqual(await exercise(bad.out, reply, true), right);
    if (reply === "deny") assert.notDeepEqual(left, right);
    else assert.deepEqual(left, right);
  }
  execFileSync(process.env.D1_NATIVE_REENTRY, [good.root, bad.root], { stdio: "inherit" });
});
