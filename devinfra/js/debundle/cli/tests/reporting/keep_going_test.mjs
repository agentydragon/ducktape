// `operations --keep-going`: refused operations are reported and skipped, and
// the published split equals the run without them.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "keep_going");
const entry = path.join(fixture, "entry.mjs");
const log = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
const tmp = process.env.TEST_TMPDIR;

function operations(args, { certified = false, profile = false } = {}) {
  const flags = certified ? [] : ["--placement-only"];
  const run = spawnSync(process.env.DEBUNDLE, [...flags, ...args], {
    encoding: "utf8",
    env: { ...process.env, DEBUNDLE_PROFILE: profile ? "1" : "0" },
  });
  assert.ifError(run.error);
  assert.equal(run.signal, null, run.stderr);
  if (profile) {
    for (const stage of [
      "parse",
      "discover",
      "link",
      "startup",
      "log",
      "publish",
      "publish-write",
      "publish-readback",
      "publish-verify",
    ]) {
      assert.match(run.stderr, new RegExp(`^debundle-profile ${stage} [0-9]+ ns$`, "m"));
    }
  } else {
    assert.doesNotMatch(run.stderr, /debundle-profile/);
  }
  return { status: run.status, verdict: JSON.parse(run.stdout) };
}

function writeLog(name, rows) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(rows));
  return file;
}

function tree(dir) {
  return Object.fromEntries(
    readdirSync(dir, { recursive: true })
      .toSorted()
      .map((file) => [file, readFileSync(path.join(dir, file), "utf8")])
  );
}

test("refused operations are listed and skipped; the accepted ones are published", () => {
  const out = path.join(tmp, "keep-going");
  const { status, verdict } = operations(["--keep-going", entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.equal(verdict.status, "partial");
  assert.deepEqual(verdict.accepted, [1, 5, 7, 8]);
  assert.deepEqual(
    verdict.refused.map(({ operation, request }) => [operation, request]),
    [2, 3, 4, 6].map((n) => [n, log[n - 1]])
  );
  const [count, stale, rename, importOrder] = verdict.refused.map((r) => r.reason);
  assert.match(count, /assignment to imported binding count/);
  assert.match(stale, /source unit 0 belongs to `a.mjs`/);
  // Operations that depend on the refused move of `count` are refused, not reinterpreted.
  assert.match(rename, /rename module `count.mjs` does not name a current module/);
  assert.match(importOrder, /counter\.mjs: imports: count\.mjs is not moved/);
  assert.deepEqual(verdict.modules.toSorted(), ["a.mjs", "b.mjs", "counter.mjs", "entry.mjs"]);

  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "loaded 14\n15 2 3\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("the result equals a strict run of the log without the refused operations", () => {
  const kept = path.join(tmp, "kept");
  const { verdict } = operations(["--keep-going", entry, path.join(fixture, "operations.json"), kept]);
  const refused = new Set(verdict.refused.map((r) => r.operation));
  const strict = path.join(tmp, "strict");
  const accepted = writeLog(
    "accepted",
    log.filter((_, i) => !refused.has(i + 1))
  );
  const run = operations([entry, accepted, strict]);
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  assert.deepEqual(run.verdict.modules, verdict.modules);
  assert.deepEqual(tree(kept), tree(strict));
});

test("without --keep-going the first refusal refuses the log", () => {
  const out = path.join(tmp, "strict-refused");
  const { status, verdict } = operations([entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /^operation 2: /);
  assert.equal(verdict.refused, undefined);
  assert.equal(existsSync(out), false);
});

test("every operation refused publishes nothing", () => {
  const out = path.join(tmp, "none");
  const { status, verdict } = operations(["--keep-going", entry, writeLog("none", [log[1], log[3]]), out]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.deepEqual(
    verdict.refused.map((r) => r.operation),
    [1, 2]
  );
  assert.equal(existsSync(out), false);
});

test("every operation accepted exits 0 with an empty refusal list", () => {
  const { status, verdict } = operations([
    "--keep-going",
    entry,
    writeLog("all", [log[0], log[4]]),
    path.join(tmp, "all"),
  ]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.accepted, [1, 2]);
  assert.deepEqual(verdict.refused, []);
});

test("retrying a refused producer keeps the original diagnostic and publishes one live counter", () => {
  const source = "counter-entry.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const seed = 7; export let count = seed; export function bump() { return ++count; }");
  const producer = (from) => ({
    op: "phases",
    source,
    phases: [{ target: "producer.mjs", units: [1, 2], importOrder: [from] }],
    imports: { [source]: ["producer.mjs"] },
  });
  const early = producer(source);
  const retry = producer("seed.mjs");
  const seed = {
    op: "phases",
    source,
    phases: [{ target: "seed.mjs", units: [0], importOrder: [] }],
    imports: { [source]: ["seed.mjs"] },
  };
  const out = path.join(tmp, "retried");
  const requests = writeLog("retry", [early, seed, retry]);
  const stopped = path.join(tmp, "retry-stopped");
  const failure = operations([input, requests, stopped], { certified: true });
  assert.equal(failure.status, 1, JSON.stringify(failure.verdict));
  assert.equal(failure.verdict.refusal.operation, 1);
  assert.equal(existsSync(stopped), false);

  const { status, verdict } = operations(["--keep-going", input, requests, out], { certified: true });
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.equal(verdict.status, "partial");
  assert.deepEqual(verdict.accepted, [2, 3]);
  assert.equal(verdict.refused[0].reason, failure.verdict.refusal.reason);
  assert.deepEqual(verdict.refused, [
    {
      operation: 1,
      request: early,
      reason:
        "phases change startup order at position 0: expected counter-entry.mjs unit 0, found counter-entry.mjs unit 1",
      primaryCause: "direct",
    },
  ]);
  assert.deepEqual(
    verdict.guarantees,
    [2, 3].map((operation) => ({ operation, level: "all-outcomes", coverage: "covered" }))
  );

  assert.deepEqual(verdict.checks, [
    { operation: 2, ids: [2], request: seed },
    { operation: 3, ids: [3], request: retry },
  ]);
  const strict = path.join(tmp, "retry-strict");
  const accepted = writeLog(
    "retry-accepted",
    verdict.checks.map((check) => check.request)
  );
  const replay = operations([input, accepted, strict], { certified: true, profile: true });
  assert.equal(replay.status, 0, JSON.stringify(replay.verdict));
  assert.deepEqual(tree(out), tree(strict));

  // Mutate through both modules. Copying the value into the facade would
  // agree at startup and go stale on the first call.
  const consumer = path.join(out, "consumer.mjs");
  writeFileSync(
    consumer,
    `
    import * as entry from "./counter-entry.mjs";
    import * as producer from "./producer.mjs";
    export const reads = [entry.count, producer.bump(), entry.count, entry.bump(), producer.count];`
  );
  assert.deepEqual(observeModule(consumer), { output: "", exports: { reads: [7, 8, 8, 9, 9] } });
});

test("staged display follows only accepted renames in a certified partial log", () => {
  const source = "rename-entry.mjs";
  const input = path.join(tmp, source);
  writeFileSync(input, "const seed = 7; export const answer = seed;");
  const move = { source, target: "value.mjs", units: [0], importOrder: [], imports: { [source]: ["value.mjs"] } };
  const rename = { op: "rename", module: "value.mjs", binding: "seed", to: "initialValue" };
  const out = path.join(tmp, "display-partial");
  const rows = writeLog("display-log", [move, { ...rename, binding: "missing", to: "staleValue" }, rename]);
  const result = operations(["--keep-going", input, rows, out], { certified: true });
  assert.equal(result.status, 2, JSON.stringify(result.verdict));
  assert.deepEqual(result.verdict.accepted, [1, 3]);
  const strict = path.join(tmp, "display-strict");
  const replay = operations([input, writeLog("display-selected", [move, rename]), strict], { certified: true });
  assert.equal(replay.status, 0, JSON.stringify(replay.verdict));
  assert.deepEqual(tree(out), tree(strict));
  assert.match(tree(out)["value.mjs"], /const initialValue/);
  assert.doesNotMatch(tree(out)["value.mjs"], /staleValue/);
});
