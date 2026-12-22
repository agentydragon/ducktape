import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/retained_alias");
const source = "entry.mjs";
const batch = {
  op: "batch",
  moves: [
    { source, target: "cell.mjs", units: [2, 3], importOrder: [] },
    { source, target: "writer.mjs", units: [4], importOrder: ["cell.mjs"] },
    { source, target: "callback.mjs", units: [5], importOrder: ["writer.mjs"] },
  ],
  imports: { [source]: ["host.mjs", "cell.mjs", "callback.mjs"] },
};
const detach = {
  source: "cell.mjs",
  target: "detached.mjs",
  units: [3],
  importOrder: ["cell.mjs"],
  imports: { [source]: ["host.mjs", "cell.mjs", "callback.mjs"], "cell.mjs": [], "writer.mjs": ["detached.mjs"] },
};
const rename = { op: "rename", module: "callback.mjs", binding: "receive", to: "deliver" };
const requests = [batch, detach, rename];

function split(ops, status, propagate = false) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "alias-"));
  cpSync(fixture, root, { recursive: true, dereference: true });
  const host = path.join(root, "host.mjs");
  if (propagate) writeFileSync(host, readFileSync(host, "utf8").replace("propagate: false", "propagate: true"));
  const log = path.join(root, "ops.json");
  writeFileSync(log, JSON.stringify(ops));
  const out = path.join(root, "out");
  const flags = status === 2 ? ["--keep-going"] : [];
  const args = ["--lower-all", ...flags, path.join(root, source), log, out];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), status !== 1);
  if (status === 1) assert.equal(verdict.certificateStartup, undefined);
  else assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return { out, verdict };
}

test("replay the accepted batch and rename around a refused imported write", async () => {
  const rejected = split(requests, 1);
  assert.match(rejected.verdict.reason, /assignment to imported binding live/);
  const kept = split(requests, 2);
  assert.deepEqual(kept.verdict.accepted, [1, 3]);
  assert.match(kept.verdict.refused[0].reason, /assignment to imported binding live/);
  const accepted = kept.verdict.accepted.map((id) => requests[id - 1]);
  const { out, verdict } = split(accepted, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  for (const file of verdict.modules) {
    assert.equal(readFileSync(path.join(kept.out, file), "utf8"), readFileSync(path.join(out, file), "utf8"));
  }
  const api = await import(pathToFileURL(path.join(out, source)));
  const { host } = await import(pathToFileURL(path.join(out, "host.mjs")));
  assert.deepEqual(host.events, ["begin", "register", "delivery", "confirm"]);
  assert.equal(host.retained.name, "deliver");
  assert.equal(api.marker, true);
  assert.equal(api.result, true);
  assert.equal(api.current, true);
  assert.equal(host.retained(false), false);
  assert.equal(api.current, false);
  assert.equal(api.seen, true);

  // Use fresh cells from the byte-identical replay. Change only the host reply.
  const other = await import(pathToFileURL(path.join(kept.out, "host.mjs")));
  other.host.propagate = true;
  await assert.rejects(import(pathToFileURL(path.join(kept.out, source))), (error) => error === "delivery");
  assert.deepEqual(other.host.events, ["begin", "register", "delivery"]);
  const cell = await import(pathToFileURL(path.join(kept.out, "cell.mjs")));
  assert.equal(cell.live, true);
  assert.equal(other.host.retained(false), false);
  assert.equal(cell.live, false);
});

test("propagating the callback failure prevents publication", () => {
  const { verdict } = split([batch, rename], 1, true);
  assert.equal(verdict.reference.end, "threw");
});

test("a true-only recording misses a changed write on the retained false delivery", async () => {
  const { out } = split([batch, rename], 0);
  async function record(replacement) {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "delivery-"));
    cpSync(out, dir, { recursive: true });
    const writer = path.join(dir, "writer.mjs");
    const text = readFileSync(writer, "utf8");
    assert.match(text, /setLive\(next\);/);
    writeFileSync(writer, text.replace("setLive(next);", replacement));
    const api = await import(pathToFileURL(path.join(dir, source)));
    const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
    const startup = { events: [...host.events], current: api.current, result: api.result, seen: api.seen };
    assert.equal(host.retained(false), false);
    return { startup, later: api.current };
  }

  const original = await record("setLive(next);");
  const dropped = await record("");
  assert.deepEqual(dropped.startup.events, original.startup.events);
  assert.equal(dropped.startup.current, false);
  assert.equal(original.startup.current, true);
  const forced = await record("setLive(true);");
  assert.deepEqual(forced.startup, original.startup);
  assert.equal(original.later, false);
  assert.equal(forced.later, true);
  const skipped = await record("if (next) setLive(next);");
  assert.deepEqual(skipped.startup, original.startup);
  assert.equal(skipped.later, true);
});
