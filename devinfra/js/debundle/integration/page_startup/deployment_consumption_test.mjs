import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
const inputs = path.join(process.env.TEST_TMPDIR, "inputs.json");
const draw = "3fe0000000000000";
const formatting = { bits: draw, radix: 36, text: "0.i" };

function trace(source, observations) {
  writeFileSync(entry, source);
  writeFileSync(inputs, JSON.stringify(observations));
  return JSON.parse(
    execFileSync(process.env.PAGE_STARTUP_RUNNER, [entry, "https://example.test", inputs], {
      encoding: "utf8",
    })
  );
}

const source = `
  if (Date.now() !== 12 || Math.random().toString(36) !== "0.i" || Date.now() !== 34) throw "wrong inputs";
`;
const observed = trace(source, { now: [12, 34], random: [draw], numberFormatting: [formatting] });
assert.equal(observed.end, "normal", JSON.stringify(observed));
assert.equal(observed.nowConsumed, 2);
assert.equal(observed.randomConsumed, 1);
assert.deepEqual(observed.calls, ["Date.now", "Math.random", "Date.now"]);

const independent = trace('if ((0.5).toString(36) !== "0.i") throw "wrong formatting";', {
  numberFormatting: [formatting],
});
assert.equal(independent.end, "normal", JSON.stringify(independent));
assert.equal(independent.randomConsumed, 0);

for (const [program, observations, reason] of [
  ["Date.now();", {}, /Date.now exhausted/],
  ["Math.random();", {}, /Math.random exhausted/],
  ["Math.random();", { numberFormatting: [formatting] }, /Math.random exhausted/],
  ["Math.random().toString(36);", { random: [draw] }, /no Number.toString observation/],
  ["Date.now();", { now: [12, 34] }, /unused Date.now/],
  ["Math.random();", { random: [draw, draw] }, /unused Math.random/],
  ["0;", { arraySorts: [{ property: "rank", keys: [[97]], order: [0] }] }, /unused Array.sort/],
]) {
  const refusal = trace(program, observations);
  assert.equal(refusal.end, "unknown", JSON.stringify(refusal));
  assert.match(refusal.reason, reason);
}

// Template setup runs first, including for a tagged expression whose source
// unit never executes. Only actual source units belong in evaluated.
const tagged = trace("function tag(v) { return v[0]; } Math.random(); const v = tag`text`;", {});
assert.equal(tagged.end, "unknown");
assert.match(tagged.reason, /Math.random exhausted/);
assert.equal(tagged.ordinal, 1);
assert.deepEqual(tagged.evaluated["entry.mjs"], [0]);
assert.equal(tagged.units, 2);

// The first continuation reads the live binding after resumption. A second
// activation is already queued and must run before the first resumes again.
function startup(update, middle) {
  return `
    let listening = false;
    function listener() {}
    async function attach() {
      if ((await true) && listening) window.addEventListener("ready", listener);
      ${middle}
      window.removeEventListener("ready", listener);
    }
    async function later() {
      await 0;
      if (listening) window.addEventListener("late", listener);
    }
    attach();
    later();
    ${update}
  `;
}

function nativeCalls(source) {
  const calls = [];
  const target = new EventTarget();
  const window = {};
  for (const method of ["addEventListener", "removeEventListener"]) {
    window[method] = (...args) => {
      calls.push(method);
      target[method](...args);
    };
  }
  vm.runInNewContext(source, { window }, { microtaskMode: "afterEvaluate" });
  return calls;
}

for (const update of ["listening = true;", ""]) {
  const program = startup(update, "await 1;");
  const actual = trace(program, {});
  assert.equal(actual.end, "normal", JSON.stringify(actual));
  const expected = nativeCalls(program);
  assert.deepEqual(
    expected,
    update ? ["addEventListener", "addEventListener", "removeEventListener"] : ["removeEventListener"]
  );
  assert.deepEqual(actual.calls, expected);
}

// The first job reaches a nonstandard Promise constructor. The later continuation is
// still queued. A synchronous-only trace would incorrectly report success.
const stopped = trace(startup("listening = true;", "const p = (async () => 1)(); p.constructor = {}; await p;"), {});
assert.equal(stopped.end, "unknown", JSON.stringify(stopped));
assert.match(stopped.reason, /intrinsic Promise constructor/);
assert.equal(stopped.phase, "jobs");
assert.equal(stopped.pendingJobs, 1);
assert.equal(stopped.ordinal, undefined);
assert.deepEqual(stopped.calls, ["addEventListener"]);

// A synchronous throw skips the drain and preserves both saved activations.
const abrupt = trace(startup('listening = true; throw "stop";', "await 1;"), {});
assert.equal(abrupt.end, "throw", JSON.stringify(abrupt));
assert.equal(abrupt.pendingJobs, 2);
assert.equal(abrupt.module, "entry.mjs");
assert.equal(abrupt.phase, undefined);
assert.deepEqual(abrupt.calls, []);
