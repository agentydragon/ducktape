import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const left = "function () { /* 🌱 A */ return 7; }";
const right = "function () { /* 🌱 B */ return 7; }";

for (const [name, setup, expression, expected] of [
  ["plain", "", 'x + ""', "return:" + left + "|"],
  ["alias", "const saved = x; x = pair[1];", 'saved + ""', "return:" + left + "|"],
  ["other", "x = pair[1];", 'x + ""', "return:" + right + "|"],
  ["missing", "x = marker;", 'x + ""', "missing"],
  [
    "override",
    "x.toString = function(){ events += 't'; return this === x ? 'custom' : 'wrong'; };",
    'x + ""',
    "return:custom|t",
  ],
  [
    "mutate",
    "x.valueOf = function(){ events += 'v'; this.toString = function(){events += 't'; return 'changed';}; return this; };",
    'x + ""',
    "return:changed|vt",
  ],
  ["primitive", "x.valueOf = function(){ events += 'v'; return 42; };", 'x + ""', "return:42|v"],
  ["hook", "x[Symbol.toPrimitive] = function(hint){ events += 'h'; return hint; };", 'x + ""', "return:default|h"],
  [
    "getter",
    "const box = { get valueOf(){ events += 'g'; return function(){ events += 'v'; return this; }; }, get toString(){ events += 's'; return function(){return 'done';}; } };",
    'box + (events += "r", "")',
    "return:done|rgvs",
  ],
  ["throw", "x.valueOf = function(){ events += 'v'; throw 'stop' + events; };", 'x + ""', "throw:stopv|v"],
]) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, name));
  const source = `
    function marker() {}
    function make(){ return [${left}, ${right}]; }
    const pair = make();
    let x = pair[0];
    export let events = "";
    ${setup}
    export const result = ${expression};
  `;
  writeFileSync(path.join(root, "entry.mjs"), source);
  execFileSync(process.env.IMPLICIT_SOURCE_RUNNER, [root, name], { stdio: "inherit" });
  assert.equal(readFileSync(path.join(root, "result"), "utf8"), expected, name);
  if (name === "missing") continue;
  for (const dir of ["", "split"]) {
    const result = await import(pathToFileURL(path.join(root, dir, "entry.mjs")).href).then(
      (m) => "return:" + m.result + "|" + m.events,
      (error) => "throw:" + error
    );
    assert.equal(result, name === "throw" ? "throw:stopv" : expected, name);
  }
}
