import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const fixture = path.join(import.meta.dirname, "fixtures/writable_global/entry.mjs");
const source = readFileSync(fixture, "utf8");
const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
const ast = path.join(process.env.TEST_TMPDIR, "program.jsonl");

function evaluate(mode = "--ast-ecmascript") {
  const parsed = execFileSync(process.env.TEST262_NATIVE_JS, ["parse", entry], { encoding: "utf8" });
  writeFileSync(ast, JSON.stringify(JSON.parse(parsed)) + "\n");
  return JSON.parse(execFileSync(process.env.TEST262_COREJS, [mode, ast], { encoding: "utf8" }));
}

// Every module gets a fresh realm. Even a successful import can replace a Node global.
const probe = path.join(process.env.TEST_TMPDIR, "probe.mjs");
writeFileSync(
  probe,
  `try {
    await import(process.argv[2]);
    console.log("normal");
  } catch (error) {
    console.log(error instanceof Error ? error.name : typeof error + ":" + error);
  }`
);

function nativeResult(file) {
  return execFileSync(process.execPath, [probe, file], { encoding: "utf8" }).trim();
}

function compare(text, expected) {
  writeFileSync(entry, text);
  const native = nativeResult(entry);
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

// A direct global write goes to the selected world. Node supplies this
// constructor as a writable data property even without the standalone heap.
writeFileSync(
  entry,
  "const saved = Uint8Array; Uint8Array = null; if (Uint8Array !== null || saved === null) throw 1;"
);
assert.equal(nativeResult(entry), "normal");
const open = evaluate("--ast");
assert.equal(open.end, "normal", JSON.stringify(open));

const standalone = { version: 1, profile: "standalone_ecmascript" };

function split(text, { deployment = standalone, host, provider, binding = "saved", status = 0 } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "globals-"));
  const input = path.join(root, "entry.mjs");
  const config = path.join(root, "deployment.json");
  const spec = path.join(root, "config.yaml");
  const modules = path.join(root, "modules");
  const out = path.join(root, "out");
  writeFileSync(input, text);
  if (provider) writeFileSync(path.join(root, "provider.mjs"), provider);
  const owner = provider ? "provider" : "main";
  mkdirSync(path.join(modules, owner), { recursive: true });
  writeFileSync(
    path.join(modules, owner, "saved.yaml"),
    `members:
  - selector: { binding: { name: ${binding} } }
imports: []
`
  );
  const moved = {
    module_roots: [owner],
    import_order: ["saved"],
    imports: [{ module: "saved" }],
  };
  const chunks = provider
    ? { main: { file: "entry.mjs", imports: [{ chunk: "provider" }] }, provider: { file: "provider.mjs", ...moved } }
    : { main: { file: "entry.mjs", ...moved } };
  writeFileSync(
    spec,
    JSON.stringify({ main_chunk_id: "main", inputs: { root: ".", js_list_path: "js-files.txt" }, chunks, host })
  );
  writeFileSync(config, JSON.stringify(deployment));
  const args = deployment ? ["--deployment", config] : [];
  const result = spawnSync(
    process.env.DEBUNDLE,
    [...args, "--spec-config", spec, "--modules-root", modules, input, out],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.status, status, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(existsSync(out), status === 0, result.stdout);
  if (status === 1) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    return verdict;
  }
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified_startup");
  assert.deepEqual(verdict.deployment, standalone);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.equal(verdict.reference.end, "normal");
  assert.deepEqual(verdict.certificateStartup, { end: "normal", world: "deployment", candidateCertifiedNormal: true });
  assert.deepEqual(
    verdict.modules.sort(),
    provider ? ["entry.mjs", "provider.mjs", "provider/saved.mjs"] : ["entry.mjs", "main/saved.mjs"]
  );
  // Run both entries in pristine processes. Their identity and construction checks must actually execute.
  for (const file of [input, path.join(out, "entry.mjs")]) execFileSync(process.execPath, [file]);
  return out;
}

const out = split(source);
execFileSync(process.env.WRITABLE_GLOBAL_RUNNER, [fixture, out], { stdio: "inherit" });
const failure = split(source, { binding: "fresh", status: 1 }).refusal.scheduleFailure;
assert.ok(failure.units.some(({ id }) => id === 4));

// The argument never returns. Preserve its write and thrown identity,
// skip the next argument and leave both the saved and live bindings usable.
for (const invoke of ["", "new "]) {
  split(`const saved = Array;
    const marker = {};
    let calls = 0;
    let later = 0;
    function replacement() { calls++; return marker; }
    function fail() { Array = replacement; throw marker; }
    let caught;
    try { ${invoke}Array(fail(), ++later); } catch (error) { caught = error; }
    if (caught !== marker || calls !== 0 || later !== 0) throw "argument completion";
    if (saved === Array || Array !== replacement || !saved.isArray(saved())) throw "stale read";
    if (${invoke}Array() !== marker || calls !== 1) throw "lost write";
    Array = saved;
    export { saved, caught };`);
}

// Resolve the callee before its argument calls back into JS. Only a fresh
// lookup after that call can see the replacement, even across a caught throw.
for (const throws of [false, true]) {
  const graph = split(`const saved = Int32Array;
    const marker = {};
    let caught = false;
    const during = new Int32Array((() => {
      try {
        [marker].forEach(item => {
          Int32Array = Uint32Array;
          ${throws ? "throw item;" : ""}
        });
      } catch (e) {
        if (e !== marker) throw e;
        caught = true;
      }
      return 1;
    })());
    const fresh = Int32Array;
    if (caught !== ${throws} || during.constructor !== saved || fresh !== Uint32Array || fresh === saved)
      throw "stale constructor";
    const alias = new fresh(during.buffer);
    if (alias[0] !== 0 || 1 / alias[0] < 0 || alias[1] !== undefined) throw "wrong bounds";
    during[0] = -1;
    if (during[0] !== -1 || alias[0] !== 4294967295) throw "lost alias";
    export { saved, fresh };`);

  const root = path.dirname(graph);
  const emitted = readFileSync(path.join(graph, "entry.mjs"), "utf8");
  const mutants = [];
  for (const [before, after, reason] of [
    ["const fresh = Int32Array;", "const fresh = saved;", "stale constructor"],
    ["new fresh(during.buffer)", "new fresh(1)", "lost alias"],
  ]) {
    const dir = path.join(root, reason);
    const changed = emitted.replace(before, after);
    assert.notEqual(changed, emitted);
    cpSync(graph, dir, { recursive: true });
    const file = path.join(dir, "entry.mjs");
    writeFileSync(file, changed);
    assert.equal(nativeResult(file), "string:" + reason);
    mutants.push(dir);
  }
  execFileSync(process.env.WRITABLE_GLOBAL_RUNNER, [path.join(root, "entry.mjs"), graph, ...mutants], {
    stdio: "inherit",
  });
}

// The dependency and the importer must use the same global record. Equal element
// widths do not imply identical constructors, prototypes or numeric conversion.
split(
  `import { signed, replace } from "./provider.mjs";
   const unsigned = Uint32Array;
   let caught = false;
   try { replace(); } catch (error) { caught = error === 19; }
   if (!caught) throw "lost throw";
   if (signed === unsigned || signed.prototype === unsigned.prototype) throw "merged identities";
   if (Int32Array !== unsigned || new signed([4294967295])[0] !== -1) throw "lost signed";
   if (new Int32Array([4294967295])[0] !== 4294967295) throw "lost write";
   function local(Int32Array) { Int32Array = 7; return Int32Array; }
   if (local(signed) !== 7 || Int32Array !== unsigned) throw "shadow leaked";`,
  {
    binding: "signed",
    provider: "export const signed = Int32Array; export function replace() { Int32Array = Uint32Array; throw 19; }",
  }
);

assert.equal(split(source + "\nnew saved(-1);", { status: 1 }).reference.cause, "engine_error");
const unconfigured = split(source, { deployment: null, status: 1 });
assert.equal(unconfigured.reference.end, "stopped");
assert.deepEqual(unconfigured.reference.unansweredHostRef, { kind: "binding", name: "Uint8Array" });
for (const name of ["Float32Array", "globalThis"]) {
  const rejected = split(source + "\n" + name + ";", { status: 1 });
  assert.equal(rejected.reference.end, "stopped");
  assert.match(rejected.reason, new RegExp("unsupported host reference " + name));
}
for (const deployment of [
  { ...standalone, version: 2 },
  { ...standalone, startup: {} },
  { ...standalone, origin: "https://example.org" },
  { profile: standalone.profile },
]) {
  assert.match(split(source, { deployment, status: 1 }).reason, /requires exactly version 1 and profile/);
}
for (const [host, reason] of [
  [{ builtins: ["ecmascript"] }, /writable globals.*host promises/],
  [{ globals: { Uint8Array: "absent" } }, /writable globals.*host promises/],
]) {
  assert.match(split(source, { host, status: 1 }).reason, reason);
}
