import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { authoredArgs, memberModule, writeAuthoredSpec } from "./authored_spec.mjs";

const tmp = process.env.TEST_TMPDIR;
const worker = `
class Worker {
  #queue;
  #working = 0;
  constructor(queue) { this.#queue = queue; }
  get pending() { return this.#queue.length; }
  get working() { return this.#working; }
  bind(callback) {
    return () => {
      this.#working++;
      callback(this);
    };
  }
  start() { this.#drain(); }
  #drain() {
    while (this.pending) {
      const task = this.#queue.shift();
      task?.();
    }
  }
}
`;

function fixture(name, body) {
  const file = path.join(tmp, name + ".mjs");
  writeFileSync(file, worker + body);
  return file;
}
function model(file) {
  return JSON.parse(execFileSync(process.env.RETRIER_PENDING, [file], { encoding: "utf8" }));
}

const entry = fixture(
  "entry",
  `
function pair() {
  return {
    length: 2,
    shift() {
      const task = this.first;
      this.first = this.second;
      this.second = null;
      this.length--;
      return task;
    }
  };
}

// A missing job is skipped. The detached second job retains its worker.
const queue = pair();
const worker = new Worker(queue);
let bound = false;
queue.first = null;
queue.second = worker.bind(receiver => { bound = receiver === worker; });
worker.start();

// Dequeue and increment before invoking the callback. A throw stops the drain.
const jobs = pair();
const stopped = new Worker(jobs);
const sentinel = {};
let exact = false;
let during = 0;
let pending = 0;
let secondRan = false;
jobs.first = stopped.bind(receiver => {
  during = receiver.working;
  pending = receiver.pending;
  throw sentinel;
});
const later = stopped.bind(() => { secondRan = true; });
jobs.second = later;
try { stopped.start(); } catch (error) { exact = error === sentinel; }
export const observations = [
  bound, worker.working, worker.pending,
  exact, during, pending, stopped.working, stopped.pending, secondRan, jobs.first === later
];
`
);
const spec = writeAuthoredSpec(tmp, entry, { owner: "worker", module: memberModule("Worker") });
const out = path.join(tmp, "out");
const verdict = JSON.parse(
  execFileSync(process.env.DEBUNDLE, authoredArgs(spec, spec.entry, out), { encoding: "utf8" })
);
assert.equal(verdict.status, "accepted", verdict.reason);
assert.equal(verdict.mode, "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
assert.ok(existsSync(path.join(out, "main", "worker.mjs")));

const expected = [true, 1, 0, true, 1, 1, 1, 1, false, true];
for (const file of [entry, path.join(out, "entry.mjs")]) {
  assert.deepEqual((await import(pathToFileURL(file))).observations, expected);
}
assert.deepEqual(model(entry), expected);

for (const [name, body] of [
  ["method", "const fake = { start: Worker.prototype.start }; fake.start();"],
  ["getter", "Worker.prototype.working;"],
]) {
  const file = fixture(name, body);
  await assert.rejects(import(pathToFileURL(file)), TypeError);
  assert.deepEqual(model(file), { throw: "TypeError", detail: "receiver does not have this private element" });
}

// A native Array exercises a host operation absent from the model.
const native = fixture(
  "array",
  `
  const queue = [];
  const worker = new Worker(queue);
  queue[0] = worker.bind(() => {});
  worker.start();
  export const observations = [worker.working, worker.pending];
`
);
assert.deepEqual((await import(pathToFileURL(native))).observations, [1, 0]);
assert.deepEqual(model(native), { unknown: "host function %Array.prototype.shift% is called" });
