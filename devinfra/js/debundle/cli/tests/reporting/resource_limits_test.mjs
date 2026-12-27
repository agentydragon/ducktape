import assert from "node:assert/strict";
import { cpSync, existsSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { debundle } from "../../check_move.mjs";

// The importer checks the moved initializer's result inside certified startup.
// Node separately executes the original and any published graph.
async function checkMove(body, expected, stop) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "resources-"));
  const entry = path.join(root, "entry.mjs");
  const modules = path.join(root, "modules");
  const moduleRoot = path.join(modules, "library");
  mkdirSync(moduleRoot, { recursive: true });
  const config = path.join(root, "config.yaml");
  const out = path.join(root, "out");
  const declarator = `result = (() => { ${body} })()`;
  const provider = `export const ${declarator};`;
  writeFileSync(path.join(root, "provider.mjs"), provider);
  writeFileSync(
    entry,
    `import { result } from "./provider.mjs";
    if (result !== ${JSON.stringify(expected)}) throw "wrong result";
    export { result };`
  );
  writeFileSync(
    path.join(moduleRoot, "result.yaml"),
    "imports: []\nmembers: [{ selector: { binding: { name: result, kind: variable_declarator } } }]\n"
  );
  writeFileSync(path.join(root, "js-files.txt"), "entry.mjs\nprovider.mjs\n");
  writeFileSync(
    config,
    `main_chunk_id: main\ninputs: { root: ${JSON.stringify(root)}, js_list_path: ${JSON.stringify(path.join(root, "js-files.txt"))} }\nchunks:\n  main:\n    unassigned_mode: { kind: inline_in_entry }\n    imports: [{ chunk: provider }]\n  provider:\n    module_roots: [library]\n    unassigned_mode: { kind: inline_in_entry }\n    import_order: [result]\n    imports: [{ module: result }]\nhost: { builtins: [ecmascript] }\n`
  );
  const verdict = debundle(
    [
      "--spec-config",
      config,
      "--modules-root",
      modules,
      "--chunk",
      "main=entry.mjs",
      "--chunk",
      "provider=provider.mjs",
      entry,
      out,
    ],
    stop ? 1 : 0
  );
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes", verdict.reason);
  assert.equal((await import(pathToFileURL(entry))).result, expected);
  if (stop) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.reference.end, "stopped", JSON.stringify(verdict.reference));
    assert.equal(verdict.reference.cause, stop.cause);
    if (stop.resource) {
      assert.equal(verdict.startupBlocker, "resource_limit");
      assert.deepEqual(verdict.reference.resource, stop.resource);
      assert.equal(verdict.reference.module, "provider.mjs");
      assert.equal(provider.slice(...verdict.reference.range), declarator);
      assert.equal(verdict.reference.missingHostLines, undefined);
    } else {
      assert.equal(
        verdict.startupBlocker,
        { model: "missing_semantics", fuel: "machine_fuel", reference_world: "reference_world" }[stop.cause]
      );
      assert.equal(verdict.reference.resource, undefined);
      assert.match(verdict.reference.reason, stop.reason);
    }
    assert.equal(existsSync(out), false);
    return;
  }
  assert.equal(verdict.reference.end, "normal");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const movedResult = verdict.modules.find((name) => name.endsWith("/result.mjs"));
  assert.ok(movedResult, JSON.stringify(verdict.modules));
  assert.equal((await import(pathToFileURL(path.join(out, "entry.mjs")))).result, expected);

  // A copied provider and an unused result module would pass the API check.
  // Only change the moved binding, then require the importer to see it.
  const changed = path.join(root, "changed");
  cpSync(out, changed, { recursive: true });
  writeFileSync(path.join(changed, movedResult), "export const result = null;");
  await assert.rejects(import(pathToFileURL(path.join(changed, "entry.mjs"))), (error) => error === "wrong result");
}

test("apply visits a throwing index before spending fuel on the rest of a sparse list", async () => {
  await checkMove(
    `
    let trace = "";
    function target() { trace += "bad"; }
    function probe(size) {
      const list = {
        get length() { trace += "l"; return size; },
        get 0() { trace += "0"; throw 17; },
        get 1() { trace += "bad"; }
      };
      try { target.apply(null, list); }
      catch (e) { if (e !== 17) throw e; trace += "!"; }
    }
    probe(32768);
    probe(32769);
    probe(1000000);
    probe("1000000");
    return trace;
  `,
    "l0!l0!l0!l0!"
  );
});

// The suspending machine grants each unit 1M transitions; the first accessor
// stays beyond that budget so these regressions still exercise exhaustion.
test("apply exhausts fuel on visited holes before a distant getter", async () => {
  await checkMove(
    `
    function target() { throw 31; }
    try { target.apply(null, { length: 3000000, get 2000000() { throw 29; } }); }
    catch (e) { return e; }
  `,
    29,
    { cause: "fuel", reason: /evaluation bound ran out/ }
  );
});

test("an effectful apply length conversion is distinct from exhaustion", async () => {
  await checkMove(
    `
    function target() { throw 31; }
    const length = { valueOf() { throw 23; } };
    try { target.apply(null, { length, get 0() { throw 17; } }); }
    catch (e) { return e; }
  `,
    23
  );
});

test("apply converts length with the number hint before reading any index", async () => {
  await checkMove(
    `
    let trace = "";
    const receiver = {};
    function inner(a) { trace += "i"; return a; }
    const length = {
      [Symbol.toPrimitive](hint) {
        if (this !== length || hint !== "number") throw 1;
        trace += "c";
        return inner.apply(null, { length: { valueOf() { return 1; } }, 0: 1.5 });
      },
      valueOf() { throw 2; }
    };
    const list = {
      get length() { trace += "l"; return length; },
      get 0() { trace += "0"; return 7; },
      get 1() { throw 3; }
    };
    function target(a) { if (this !== receiver || a !== 7) throw 4; trace += "t"; }
    target.apply(receiver, list);
    return trace;
  `,
    "lci0t"
  );
});

test("apply length does not fall back after an invalid exotic hook", async () => {
  await checkMove(
    `
    let count = 0;
    function target() { count += 100; }
    function probe(length) {
      try { target.apply(null, { length, get 0() { count += 100; } }); }
      catch (e) { count++; }
    }
    probe({ [Symbol.toPrimitive]: 1, valueOf() { count += 100; } });
    probe({ [Symbol.toPrimitive]() { return {}; }, valueOf() { count += 100; } });
    return count;
  `,
    2
  );
});

test("apply cannot guess the result of an unanswered call during conversion", async () => {
  await checkMove(
    `
    function target() { return "called"; }
    const length = { valueOf() { return unavailableLength(); } };
    try { return target.apply(null, { length }); }
    catch { return "caught"; }
  `,
    "caught",
    { cause: "reference_world", reason: /unavailableLength/ }
  );
});

test("borrowed map looks up toString after a reentrant valueOf", async () => {
  await checkMove(
    `
    let log = "";
    function replace() {
      log += "replace ";
      this.toString = function () { log += "new "; return "1"; };
    }
    const length = {
      valueOf() {
        replace.apply(this, { length: { [Symbol.toPrimitive](hint) { log += hint + " "; return 0; } } });
        return this;
      },
      toString() { throw "stale"; }
    };
    const receiver = { check: [].map, length, get 0() { log += "index "; } };
    try { receiver.check(null); } catch { log += "caught"; }
    return log;
    `,
    "number replace new caught"
  );
});

test("borrowed every stops on an unanswered length call before callback rejection", async () => {
  await checkMove(
    `
    const receiver = {
      check: [].every,
      length: { [Symbol.toPrimitive]() { return unavailableLength(); } }
    };
    try { receiver.check(null); } catch { return "caught"; }
    `,
    "caught",
    { cause: "reference_world", reason: /unavailableLength/ }
  );
});

test("borrowed filter preserves exhaustion inside length conversion", async () => {
  await checkMove(
    `
    function target() {}
    const length = {
      valueOf() {
        return target.apply(null, { length: 3000000, get 2000000() { throw 29; } });
      }
    };
    const receiver = { check: [].filter, length };
    try { receiver.check(null); } catch (e) { return e; }
    `,
    29,
    { cause: "fuel", reason: /evaluation bound ran out/ }
  );
});

test("dense Set and Map snapshots consume the entry past 4096", async () => {
  await checkMove(
    `
    function entries(first, last) {
      let items = [first];
      while (items.length < 4096) items = items.concat(items);
      items.push(last);
      return items;
    }
    const keys = new Set(entries(1, 2));
    const values = new Map(entries([1, "old"], [1, "updated"]));
    if (keys.size !== 2 || !keys.has(2)) throw 1;
    return values.get(1);
  `,
    "updated"
  );
});

for (const name of ["Map", "Set"]) {
  test(`${name} refuses a sparse snapshot without materializing its declared length`, async () => {
    await checkMove(
      `
      const input = new Array(4294967295);
      Object.defineProperty(input, "0", { get() { throw 37; } });
      try { new ${name}(input); } catch (e) { return e; }
    `,
      37,
      { cause: "resource_limit", resource: { operation: "array_snapshot", limit: 4098, requested: 4294967295 } }
    );
  });
}

test("typed arrays share the byte budget across element widths and preserve aliased tail writes", async () => {
  await checkMove(
    `
    const bytes = new Uint8Array(4194304);
    const words = new Uint16Array(bytes.buffer, 4194302, 1);
    const other = new Uint16Array(1048577);
    if (bytes[4194303] !== 0 || words[0] !== 0) throw 1;
    words[0] = 257;
    if (bytes[4194302] !== 1 || bytes[4194303] !== 1) throw 2;
    bytes[4194303] = 0;
    bytes[4194302] = 0;
    if (words[0] !== 0 || bytes[4194304] !== undefined) throw 3;
    if (other[1048576] !== 0 || other.length !== 1048577) throw 4;
    return words.buffer.byteLength;
  `,
    4194304
  );
});

test("copies keep their own bytes and an invalid byte length throws synchronously", async () => {
  await checkMove(
    `
    const original = [4, 5];
    const copy = new Uint8Array(original);
    original[0] = 8;
    new Uint8Array(copy.buffer)[1] = 9;
    if (copy[0] !== 4 || copy[1] !== 9 || original[1] !== 5) throw 1;
    try { new Uint32Array(9007199254740991); } catch (e) { return "caught"; }
  `,
    "caught"
  );
});

test("an over-budget backing store stops before a JavaScript catch can run", async () => {
  await checkMove(
    `
    try { return new Uint32Array(1048577).byteLength; }
    catch (e) { return -1; }
  `,
    4194308,
    { cause: "resource_limit", resource: { operation: "typed_array_allocate", limit: 4194304, requested: 4194308 } }
  );
});

test("string replacement counts expanded suffixes, even inside try", async () => {
  await checkMove(
    `let s = "x";
    for (let i = 0; i < 15; ++i) s += s;
    try { return s.replace("", "$'$'").length; } catch { return -1; }`,
    98304,
    { cause: "resource_limit", resource: { operation: "string_replace_output", limit: 65536 } }
  );
});

test("a replacement at the output limit can finish", async () => {
  await checkMove(
    `let s = "x";
    for (let i = 0; i < 15; ++i) s += s;
    return s.replace("", "$'").length;`,
    65536
  );
});

for (const [method, access] of [
  ["get", "void p.answer"],
  ["set", "p.answer = 1"],
]) {
  test(`Proxy ${method} depth counts forwarding but allows the final trap to throw`, async () => {
    function body(depth) {
      return `
        let p = new Proxy({}, { ${method}() { throw 42; } });
        for (let i = 1; i < ${depth}; ++i) p = new Proxy({ __proto__: p }, {});
        try { ${access}; } catch (value) { return value; }`;
    }
    await checkMove(body(32), 42);
    await checkMove(body(33), 42, { cause: "resource_limit", resource: { operation: `proxy_${method}`, limit: 32 } });
  });
}

test("Proxy ownKeys limits array-like results after reading length", async () => {
  function body(length) {
    return `
      const result = { get length() { return ${length}; }, get 0() { throw 17; } };
      const p = new Proxy({}, { ownKeys() { return result; } });
      try { Reflect.ownKeys(p); } catch (value) { return value; }`;
  }
  await checkMove(body(1024), 17);
  await checkMove(body(1025), 17, {
    cause: "resource_limit",
    resource: { operation: "proxy_own_keys", limit: 1024, requested: 1025 },
  });
});
