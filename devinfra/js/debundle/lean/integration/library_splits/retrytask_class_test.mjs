import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";

const tmp = process.env.TEST_TMPDIR;
const host = path.join(tmp, "host.mjs");
writeFileSync(
  host,
  `
  const draws = [0.5, 0.75];
  globalThis.clock = {
    get random() {
      console.log("lookup");
      return function () {
        if (this !== clock) throw new Error("wrong receiver");
        console.log("draw");
        return draws.shift();
      };
    },
    now() { console.log("timestamp"); return 23; }
  };
`
);

const setup = 'console.log("setup");';
const task = `class Task {
  id = clock.random().toString(36).slice(2);
  timestamp = clock.now();
}`;
const consume = `
  console.log("defined");
  const first = new Task();
  const second = new Task();
  console.log(first.id, first.timestamp, second.id, second.timestamp);
`;
const entry = path.join(tmp, "entry.mjs");
const move = path.join(tmp, "move.json");
writeFileSync(
  move,
  JSON.stringify([
    { source: "entry.mjs", target: "task.mjs", units: [1], importOrder: [], imports: { "entry.mjs": ["task.mjs"] } },
  ])
);

function split(out, status) {
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, move, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  assert.equal(existsSync(out), status === 0);
  return JSON.parse(run.stdout);
}

function trace(file) {
  return execFileSync(process.execPath, ["--import", host, file], { encoding: "utf8" });
}

writeFileSync(entry, [setup, task, consume].join("\n"));
const out = path.join(tmp, "out");
assert.deepEqual(split(out, 0).modules.toSorted(), ["entry.mjs", "task.mjs"]);
const expected = "setup\ndefined\nlookup\ndraw\ntimestamp\nlookup\ndraw\ntimestamp\ni 23 r 23\n";
assert.equal(trace(entry), expected);
assert.equal(trace(path.join(out, "entry.mjs")), expected);

// The same move would advance a static field's lookup and draw before setup.
const eager = task.replace("id =", "static id =");
writeFileSync(entry, [setup, eager, consume].join("\n"));
const rejected = split(path.join(tmp, "rejected"), 1);
assert.match(rejected.reason, /cannot exchange units 0 and 1/);
assert.equal(trace(entry), "setup\nlookup\ndraw\ndefined\ntimestamp\ntimestamp\nundefined 23 undefined 23\n");
const early = path.join(tmp, "early.mjs");
writeFileSync(early, [eager, setup, consume].join("\n"));
assert.equal(trace(early), "lookup\ndraw\nsetup\ndefined\ntimestamp\ntimestamp\nundefined 23 undefined 23\n");
