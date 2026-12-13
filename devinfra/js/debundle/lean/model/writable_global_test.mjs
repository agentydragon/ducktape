import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const fixture = path.join(import.meta.dirname, "fixtures/writable_global/entry.mjs");
const source = readFileSync(fixture, "utf8");
const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
const ast = path.join(process.env.TEST_TMPDIR, "program.jsonl");

function evaluate(profile) {
  const parsed = execFileSync(process.env.TEST262_NATIVE_JS, ["parse", entry], { encoding: "utf8" });
  writeFileSync(ast, JSON.stringify({ ...JSON.parse(parsed), profile }) + "\n");
  return JSON.parse(execFileSync(process.env.TEST262_COREJS, ["--ast-ecmascript", ast], { encoding: "utf8" }));
}

// Every module gets a fresh realm. Even a successful import can replace a Node global.
const probe = path.join(process.env.TEST_TMPDIR, "probe.mjs");
writeFileSync(
  probe,
  `try {
    await import("./entry.mjs");
    console.log("normal");
  } catch (error) {
    console.log(error instanceof Error ? error.name : typeof error + ":" + error);
  }`
);

function compare(text, expected) {
  writeFileSync(entry, text);
  const native = execFileSync(process.execPath, [probe], { encoding: "utf8" }).trim();
  assert.equal(native, expected, text);
  const result = evaluate();
  assert.equal(result.end, expected === "normal" ? "normal" : "throw", JSON.stringify(result));
  assert.equal(result.detail, expected === "normal" ? "" : native, text);
}

compare(
  `const bytes = new Uint8Array(2);
   Uint8Array.prototype[2] = 9;
   if (bytes[0] !== 0 || 1 / bytes[0] < 0 || bytes[2] !== undefined || 2 in bytes) throw "bad backing";`,
  "normal"
);

compare(source, "normal");
compare(source + "\nsaved(1);", "TypeError");
compare(source + "\nnew saved(-1);", "RangeError");
compare(source + "\nUint8Array(1);", "string:replacement");
compare(source + "\nUint8Array = null; if (typeof Uint8Array !== 'object') throw 'stale typeof';", "normal");
compare(source + "\nUint8Array = null; new Uint8Array(1);", "TypeError");

// Hoisting the fresh read across the call is exactly the reordering Operations refuses.
const read = "const fresh = Uint8Array;";
compare(read + "\n" + source.replace(read, ""), "string:stale lookup");
compare(
  `const saved = Uint8Array;
   function shadow(Uint8Array) { Uint8Array = 8; return Uint8Array; }
   if (shadow(1) !== 8 || saved !== Uint8Array) throw "shadow leaked";`,
  "normal"
);
compare("let Uint8Array = 1; Uint8Array++; if (Uint8Array !== 2) throw 'module binding';", "normal");
compare(
  `const saved = Uint8Array;
   try { (() => { Uint8Array = Uint16Array; throw 19; })(); }
   catch (error) { if (error !== 19) throw error; }
   if (new saved(2).byteLength !== 2 || new Uint8Array(2).byteLength !== 4) throw "write lost";`,
  "normal"
);

compare(
  `Uint8Array = function () { return this; };
   if (Uint8Array.name !== "Uint8Array" || Uint8Array() !== undefined) throw "incorrect reference";`,
  "normal"
);

// Neither an unmodeled constructor nor a global object alias is a known absent binding.
for (const name of ["Float32Array", "globalThis"]) {
  writeFileSync(entry, `try { ${name}; } catch (error) { throw "unexpected catch"; }`);
  const result = evaluate();
  assert.equal(result.end, "unknown", JSON.stringify(result));
  assert.equal(result.detail, "unsupported host reference " + name);
}

// The open-world mode used by the CLI has no fresh-realm assumption.
writeFileSync(entry, "Uint8Array = null;");
const open = evaluate("open-world-references");
assert.equal(open.end, "malformed", JSON.stringify(open));
assert.match(open.detail, /expected a binding in linked assignment/);

execFileSync(process.env.WRITABLE_GLOBAL_RUNNER, [fixture], { stdio: "inherit" });
