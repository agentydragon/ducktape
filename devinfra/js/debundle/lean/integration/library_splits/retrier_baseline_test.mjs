import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const packageRoot = process.argv[2];
const { name, version, type, exports } = JSON.parse(readFileSync(path.join(packageRoot, "package.json"), "utf8"));
assert.deepEqual(
  [name, version, type, exports.import.default],
  ["@humanwhocodes/retry", "0.4.3", "module", "./dist/retrier.js"]
);
const source = path.join(packageRoot, exports.import.default);
const originalBytes = readFileSync(source);
assert.equal(
  createHash("sha256").update(originalBytes).digest("hex"),
  "86a1ccc63d7cce261886d404d4e3aa38dd40bbf802d9c3e9340ca047e5e86e66"
);

async function loadPublic(entry) {
  const mod = await import(pathToFileURL(path.resolve(entry)).href);
  assert.deepEqual(Object.keys(mod), ["Retrier"]);
  return mod.Retrier;
}

async function consume(Retrier) {
  const retrier = new Retrier(() => assert.fail("success should not call the retry predicate"));
  const value = await retrier.retry(async () => 42);
  assert.equal(value, 42);
  return value;
}

async function distinguishOrderAndError(Retrier) {
  const trace = [];
  const error = new Error("task failed");
  const retrier = new Retrier(
    (reason) => {
      assert.equal(reason, error);
      trace.push("check:failed");
      return false;
    },
    { concurrency: 1 }
  );
  let release;
  const held = new Promise((resolve) => {
    release = resolve;
  });
  const first = retrier.retry(async () => {
    trace.push("first:start");
    await held;
    trace.push("first:write");
    throw error;
  });
  const second = retrier.retry(async () => {
    trace.push("second:start", "second:write");
    return 7;
  });
  const results = Promise.allSettled([first, second]);
  const queued = [retrier.working, retrier.pending, retrier.retrying];
  assert.deepEqual(trace, ["first:start"]);
  assert.deepEqual(queued, [1, 1, 0]);
  const queueTrace = [];
  const shift = Array.prototype.shift;
  let pair;
  try {
    Array.prototype.shift = function () {
      // During release, the Retrier is idle with exactly one pending job.
      // Forward the actual method with the receiver it was given.
      const observe =
        retrier.working === 0 && retrier.pending === 1 && this.length === 1 && typeof this[0] === "function";
      const first = observe ? this[0] : undefined;
      const task = Reflect.apply(shift, this, []);
      if (observe) queueTrace.push([task === first, retrier.pending, retrier.working]);
      return task;
    };
    release();
    pair = await results;
  } finally {
    Array.prototype.shift = shift;
  }
  const [left, right] = pair;
  assert.deepEqual(left, { status: "rejected", reason: error });
  assert.equal(left.reason, error);
  assert.deepEqual(right, { status: "fulfilled", value: 7 });
  const drained = [retrier.working, retrier.pending, retrier.retrying];
  assert.deepEqual(drained, [0, 0, 0]);
  assert.deepEqual(trace, ["first:start", "first:write", "check:failed", "second:start", "second:write"]);
  assert.deepEqual(queueTrace, [[true, 0, 0]]);
  return { trace, queueTrace, queued, drained, error: left.reason.message, value: right.value };
}

async function observe(entry) {
  const Retrier = await loadPublic(entry);
  return { success: await consume(Retrier), discriminator: await distinguishOrderAndError(Retrier) };
}

const operation = fileURLToPath(new URL("./retrier/move_limits.json", import.meta.url));
const split = path.join(process.env.TEST_TMPDIR, "operations");
const verdict = JSON.parse(execFileSync(process.env.OPERATIONS, [source, operation, split]));
assert.equal(verdict.status, "accepted");
assert.deepEqual(readdirSync(split).sort(), ["entry.mjs", "retry-limits.mjs"]);
const limits = await import(pathToFileURL(path.join(split, "retry-limits.mjs")).href);
assert.deepEqual({ ...limits }, { MAX_TASK_TIMEOUT: 60000, MAX_TASK_DELAY: 100, MAX_CONCURRENCY: 1000 });
const original = await observe(source);
assert.deepEqual(await observe(path.join(split, "entry.mjs")), original);

// A batch takes the graph route. Forward the last limit from its new owner
// and exercise the same queue and failure paths through the published entry.
const graph = path.join(process.env.TEST_TMPDIR, "forwarded");
const requests = path.join(process.env.TEST_TMPDIR, "forward.json");
const [move] = JSON.parse(readFileSync(operation, "utf8"));
const entry = path.basename(source);
writeFileSync(
  requests,
  JSON.stringify([
    { op: "batch", moves: [{ ...move, source: entry }] },
    { source: move.target, target: "concurrency.mjs", units: [2] },
  ])
);
const forwarded = JSON.parse(execFileSync(process.env.OPERATIONS, [source, requests, graph]));
assert.equal(forwarded.status, "accepted");
assert.deepEqual(readdirSync(graph).sort(), ["concurrency.mjs", entry, move.target].sort());
const remaining = await import(pathToFileURL(path.join(graph, move.target)));
const concurrency = await import(pathToFileURL(path.join(graph, "concurrency.mjs")));
assert.deepEqual({ ...remaining }, { MAX_TASK_TIMEOUT: 60000, MAX_TASK_DELAY: 100 });
assert.deepEqual({ ...concurrency }, { MAX_CONCURRENCY: 1000 });
assert.deepEqual(await observe(path.join(graph, entry)), original);

assert.deepEqual(readFileSync(source), originalBytes);
console.log(JSON.stringify({ original, candidate: verdict.status }));
