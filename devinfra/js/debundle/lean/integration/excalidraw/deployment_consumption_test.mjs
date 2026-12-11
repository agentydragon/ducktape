import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";

const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
const inputs = path.join(process.env.TEST_TMPDIR, "inputs.json");
const draw = "3fe0000000000000";
const formatting = { bits: draw, radix: 36, text: "0.i" };

function trace(source, observations) {
  writeFileSync(entry, source);
  writeFileSync(inputs, JSON.stringify({ random: [], platform: "Linux", userAgent: "test", ...observations }));
  return JSON.parse(
    execFileSync(process.env.EDITOR_INIT_RUNNER, [entry, "https://example.test", inputs], {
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

const storage = `
  if (window.localStorage !== localStorage || localStorage === sessionStorage ||
      typeof localStorage.getItem !== "function" || !("getItem" in sessionStorage)) throw "storage objects";
  if (localStorage.getItem("seed") !== "initial" || localStorage.getItem("absent") !== null) throw "seed";
  localStorage.setItem("flag", true);
  if (localStorage.getItem("flag") !== "true" || sessionStorage.getItem("flag") !== null) throw "local flag";
  sessionStorage.setItem("flag", 9);
  localStorage.removeItem("flag");
  if (localStorage.getItem("flag") !== null || sessionStorage.getItem("flag") !== "9") throw "session flag";
`;
const localStorage = [["seed", "initial"]];
const areas = trace(storage, { localStorage, sessionStorage: [] });
assert.equal(areas.end, "normal", JSON.stringify(areas));
const missingArea = trace(storage, { localStorage });
assert.equal(missingArea.end, "unknown", JSON.stringify(missingArea));
assert.match(missingArea.reason, /Storage call requires an explicit initial area/);

// Template setup runs first, including for a tagged expression whose source
// unit never executes. Only actual source units belong in evaluated.
const tagged = trace("function tag(v) { return v[0]; } Math.random(); const v = tag`text`;", {});
assert.equal(tagged.end, "unknown");
assert.match(tagged.reason, /Math.random exhausted/);
assert.equal(tagged.ordinal, 1);
assert.deepEqual(tagged.evaluated["entry.mjs"], [0]);
assert.equal(tagged.units, 2);
