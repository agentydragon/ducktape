import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { test } from "node:test";
import { dump } from "../estree/acorn/parser.mjs";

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

compare(
  "async return reads then synchronously and adopts nested results in FIFO order",
  `
  const x = {get then() {
    note("get");
    return function(yes, no) {
      note(this === x);
      yes({ then(done) { note("nested"); done(3); } });
      no(4);
      throw 5;
    };
  }};
  async function result() { return x; }
  Promise.resolve().then(() => note("first"));
  result().then(v => note(v), e => note(e));
  Promise.resolve().then(() => note("last"));
  note("sync");
`,
  ["get", "sync", "first", "true", "last", "nested", "3"]
);

compare(
  "await and Promise.resolve read constructor once each and reuse the promise without Get(then)",
  `
  const value = {};
  const p = Promise.resolve(value);
  Object.defineProperty(p, "constructor", { get() { note(this === p); return Promise; } });
  Object.defineProperty(p, "then", { get() { throw "unexpected then"; } });
  note(Promise.resolve(p) === p);
  Promise.resolve().then(() => note("first"));
  async function wait() { note((await p) === value); }
  wait();
  Promise.resolve().then(() => note("last"));
  note("sync");
`,
  ["true", "true", "true", "sync", "first", "true", "last"]
);

compare(
  "a throwing promise constructor resumes catch before suspension",
  `
  const reason = {};
  const p = Promise.resolve(0);
  Object.defineProperty(p, "constructor", { get() { note("get"); throw reason; } });
  async function wait() {
    try { await p; } catch (e) { note(e === reason); }
    await 0;
    note("resumed");
  }
  Promise.resolve().then(() => note("queued"));
  wait();
  note("sync");
`,
  ["get", "true", "sync", "queued", "resumed"]
);

compare(
  "await and return preserve a non-callable object across two distinct lookups",
  `
  const x = {get then() { note("get"); return 42; }};
  async function pass() { const y = await x; note(y === x); return y; }
  pass().then(v => note(v === x));
  note("sync");
`,
  ["get", "sync", "true", "get", "true"]
);

compare(
  "await getter failures suspend before catch; return and method failures reject",
  `
  const reason = {};
  const x = {get then() { note("get"); throw reason; }};
  async function wait() {
    try { await x; } catch (e) { note(e === reason); }
    try { await { then() { throw 9; } }; } catch (e) { note(e); }
  }
  async function fail() { return x; }
  wait();
  fail().catch(e => note(e === reason));
  note("sync");
`,
  ["get", "get", "sync", "true", "true", "9"]
);

compare(
  "two suspended callers keep distinct frames and share the reaction queue",
  `
  const x = { then(resolve) { note(this === x); resolve(1); } };
  async function wait(n) { note(n + (await x)); }
  wait(10);
  Promise.resolve().then(() => note("between"));
  wait(20);
  note("sync");
`,
  ["sync", "true", "between", "true", "11", "21"]
);

compare(
  "a resumed async return rejects its own promise",
  `
  async function cycle() { await 0; return p; }
  const p = cycle();
  p.catch(e => note(e instanceof TypeError));
`,
  ["true"]
);

test("recursive await adoption stays bounded", () => {
  assert.equal(
    model('let trace = ""; const x = { then(resolve) { resolve(x); } }; (async () => { await x; })();', 4),
    null
  );
});
