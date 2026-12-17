import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const spelling = "function () { /* live */ return value; }";
for (const [control, expected] of [
  ["normal", "L" + spelling + spelling + "R|psf"],
  ["missing", "missing"],
  ["first", "first"],
  ["early", "p"],
  ["late", "ps"],
]) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, control));
  const source = `
    function marker() {}
    function make(value){ return ${spelling}; }
    export const selected = make(7);
    export const other = make(9);
    export let events = "";
    function prefix(){events += "p"; ${control === "early" ? "throw events;" : ""} return "L";}
    function suffix(){events += "s"; ${control === "late" ? "throw events;" : ""} return "R";}
    function finish(a,b,c){events += "f"; return a+b+c;}
    function again(a,b,c){return finish(a+b, selected + "", c);}
    function present(x){return again(${control === "first" ? 'x + "", prefix()' : 'prefix(), x + ""'}, suffix());}
    export const result = present(${control === "missing" || control === "early" ? "marker" : "selected"});
  `;
  writeFileSync(path.join(root, "entry.mjs"), source);
  execFileSync(process.env.RETURN_ARGUMENT_RUNNER, [root, control], { stdio: "inherit" });
  assert.equal(readFileSync(path.join(root, "result"), "utf8"), expected);
  assert.equal(existsSync(path.join(root, "split")), control === "normal");
  if (control === "missing" || control === "first") continue;
  for (const dir of control === "normal" ? ["", "split"] : [""]) {
    const loaded = import(pathToFileURL(path.join(root, dir, "entry.mjs")).href);
    if (control !== "normal") {
      await assert.rejects(loaded, (error) => error === expected);
      continue;
    }
    const mod = await loaded;
    assert.equal(mod.result + "|" + mod.events, expected);
    assert.notEqual(mod.selected, mod.other);
    assert.deepEqual([mod.selected(), mod.other()], [7, 9]);
    assert.equal(String(mod.selected), spelling);
  }
}

const fresh = "function () { /* 🌱 */ return 1; }";
for (const [control, argument] of [
  ["wrapper", fresh],
  ["missing", "marker"],
]) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, control));
  const source = `
    function marker() {}
    function wrap(fn){ /* live */ return fn + ""; }
    export const result = wrap(${argument});
    const other = function () { return 1; };
    other.valueOf = function () {
      this.toString = function () { return this === other ? "changed" : "wrong"; };
      return this;
    };
    export const custom = wrap(other);
  `;
  writeFileSync(path.join(root, "entry.mjs"), source);
  execFileSync(process.env.RETURN_ARGUMENT_RUNNER, [root, control], { stdio: "inherit" });
  const result = readFileSync(path.join(root, "result"), "utf8");
  if (control === "missing") {
    assert.equal(result, "missing");
    assert.equal(existsSync(path.join(root, "split")), false);
    continue;
  }
  assert.equal(result, fresh + "|changed");
  for (const dir of ["", "split"]) {
    const mod = await import(pathToFileURL(path.join(root, dir, "entry.mjs")).href);
    assert.equal(mod.result + "|" + mod.custom, result);
  }
}
