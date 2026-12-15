import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { test } from "node:test";
import { dump } from "../frontend/parser.mjs";

function model(source, budget = 32) {
  const input = JSON.stringify({ source: dump(source, { includeOpaqueCaptures: true }), budget }) + "\n";
  return JSON.parse(execFileSync(process.env.RUNNER, { input, encoding: "utf8" }));
}

function compare(name, body, expected) {
  test(name, async () => {
    const source = 'export let trace = ""; function note(x) { trace += x + ";"; } ' + body;
    const native = await import("data:text/javascript," + encodeURIComponent(source));
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(native.trace, expected.join(";") + ";");
    assert.equal(model(source), native.trace);
  });
}

compare(
  "Get happens once, call uses the original receiver and the shared FIFO",
  `
  const x = { get then() {
    note("get");
    return function(resolve) {
      if (this === x) note("receiver");
      resolve(7);
    };
  }};
  Promise.resolve().then(() => note("first"));
  Promise.resolve(x).then(v => note(v));
  Promise.resolve().then(() => note("last"));
  note("sync");
`,
  ["get", "sync", "first", "receiver", "last", "7"]
);

compare(
  "non-callable then fulfills with the original object",
  `
  const x = { get then() { note("get"); return 3; } };
  Promise.resolve(x).then(v => note(v === x));
  note("sync");
`,
  ["get", "sync", "true"]
);

compare(
  "getter and call throws reject with the original reason",
  `
  const reason = {};
  Promise.resolve({ get then() { throw reason; } }).catch(e => note(e === reason));
  Promise.resolve({ then() { throw 12; } }).catch(e => note(e));
  note("sync");
`,
  ["sync", "true", "12"]
);

compare(
  "guard precedes Get and survives nested pending resolutions",
  `
  new Promise((resolve, reject) => {
    resolve({get then() {
      reject(1);
      return function(yes, no) {
        yes({ then(done) { done(8); } });
        no(2);
        throw 3;
      };
    }});
    throw 4;
  }).then(v => note(v), e => note(e));
`,
  ["8"]
);

compare(
  "a reaction result adopts another Promise",
  `
  Promise.resolve(1).then(v => Promise.resolve(v + 1)).then(v => note(v));
`,
  ["2"]
);

compare(
  "first rejection wins",
  `
  Promise.resolve({ then(yes, no) {
    no(5);
    yes({get then() { note("unexpected"); }});
    throw 7;
  }}).catch(e => note(e));
`,
  ["5"]
);

compare(
  "returning from then leaves the pair live until a later call",
  `
  let finish;
  Promise.resolve({ then(yes, no) {
    finish = () => { yes(9); no(10); };
    return 11;
  }}).then(v => note(v), e => note(e));
  Promise.resolve().then(() => { note("later"); finish(); });
`,
  ["later", "9"]
);

compare(
  "self resolution rejects with a TypeError",
  `
  const p = Promise.resolve({ then(yes) { yes(p); } });
  p.catch(e => note(e instanceof TypeError));
`,
  ["true"]
);

test("recursive adoption consumes a job per turn", () => {
  assert.equal(model('let trace = ""; const x = { then(resolve) { resolve(x); } }; Promise.resolve(x);', 4), null);
});
