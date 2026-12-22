import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const second = "function () { /* selected */ return 7; }";
for (const [name, expected] of [
  ["plain", "return:L" + second + "R|cpvsa"],
  ["spread", "return:LM" + second + "R|cpvsa"],
  ["missing", "missing"],
  ["callee", "throw:c|c"],
  ["prefix", "throw:cp|cp"],
  ["conversion", "throw:cpv|cpv"],
  ["suffix", "throw:cpvs|cpvs"],
  ["body", "throw:cpvsa|cpvsa"],
]) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, name));
  const effect = (phase, event) => "events += '" + event + "';" + (name === phase ? "throw events;" : "");
  const source = `
    function marker() {}
    function make(){return [function () { /* first */ return 7; }, ${second}];}
    const pair = make();
    export let events = "";
    let x = pair[0];
    let sink = function(a,b,c,d){${effect("body", "a")} return a+b+c+(d || "");};
    function select(){${effect("callee", "c")} return sink;}
    function earlier(){
      ${effect("prefix", "p")}
      sink = function(){ throw "late lookup"; };
      x = ${name === "missing" ? "marker" : "pair[1]"};
      x.valueOf = function(){${effect("conversion", "v")} return this;};
      return ${name === "spread" ? '["L","M"]' : '"L"'};
    }
    function later(){${effect("suffix", "s")} x = pair[0]; return "R";}
    export const result = select()(${name === "spread" ? "..." : ""}earlier(), x + "", later());
  `;
  writeFileSync(path.join(root, "entry.mjs"), source);
  execFileSync(process.env.IMPLICIT_SOURCE_RUNNER, [root, name], { stdio: "inherit" });
  assert.equal(readFileSync(path.join(root, "result"), "utf8"), expected, name);
  if (name === "missing") {
    assert.equal(existsSync(path.join(root, "split")), false);
    continue;
  }
  for (const dir of ["", "split"]) {
    const result = await import(pathToFileURL(path.join(root, dir, "entry.mjs")).href).then(
      (m) => "return:" + m.result + "|" + m.events,
      (error) => "throw:" + error + "|" + error
    );
    assert.equal(result, expected, name);
  }
}
