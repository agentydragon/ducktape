import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { authoredArgs, writeAuthoredSpec } from "./authored_spec.mjs";
import { entryGraph } from "./entry_graph.mjs";

const tmp = process.env.TEST_TMPDIR;
const setup = "const setup = { ready: true };";
const task = `class Task {
  static draws = ["first", "second"];
  static index = 0;
  static trace = [];
  static clock = {
    get random() {
      Task.trace.push("lookup");
      return function () {
        if (this !== Task.clock) throw new Error("wrong receiver");
        Task.trace.push("draw");
        return Task.draws[Task.index++];
      };
    },
    now() { Task.trace.push("timestamp"); return 23; }
  };
  id = Task.clock.random();
  timestamp = Task.clock.now();
}`;
const consume = `
  const first = new Task();
  const second = new Task();
  export const observations = [
    setup.ready, first.id, first.timestamp, second.id, second.timestamp, [...Task.trace]
  ];
`;
const entry = path.join(tmp, "entry.mjs");
let spec;

function split(out, status) {
  const run = spawnSync(process.env.DEBUNDLE, authoredArgs(spec, spec.entry, out), { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  assert.equal(run.status, status, verdict.reason ?? run.stderr);
  assert.equal(existsSync(out), status === 0);
  if (status === 0) {
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.mode, "certified_startup");
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.ok(existsSync(path.join(out, "main", "task.mjs")));
  } else {
    assert.equal(verdict.status, "rejected");
  }
  return verdict;
}

async function trace(file) {
  return JSON.parse(JSON.stringify((await entryGraph(file)).api.observations));
}

function taskModule() {
  return writeAuthoredSpec(tmp, entry, {
    owner: "task",
    module: 'imports: []\nmembers:\n  - selector: { binding: { name: "Task" } }',
    host: { builtins: ["ecmascript"] },
  });
}

writeFileSync(entry, [setup, task, consume].join("\n"));
spec = taskModule();
const out = path.join(tmp, "out");
split(out, 0);
const expected = [true, "first", 23, "second", 23, ["lookup", "draw", "timestamp", "lookup", "draw", "timestamp"]];
assert.deepEqual(await trace(entry), expected);
assert.deepEqual(await trace(path.join(out, "entry.mjs")), expected);

// Moving an eager class field across setup would run its clock call at import time.
const eager = task.replace("id =", "static id =");
writeFileSync(entry, [setup, eager, consume].join("\n"));
spec = taskModule();
const rejected = split(path.join(tmp, "rejected"), 1);
assert.ok(rejected.refusal.scheduleFailure, rejected.reason);
assert.deepEqual(await trace(entry), [true, null, 23, null, 23, ["lookup", "draw", "timestamp", "timestamp"]]);
