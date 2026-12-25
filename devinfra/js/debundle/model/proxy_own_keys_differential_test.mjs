import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { dump } from "../frontend/parser.mjs";

function run(source) {
  const file = path.join(process.env.TEST_TMPDIR, "keys.jsonl");
  const input = {
    ...dump(source, { includeOpaqueCaptures: true }),
    symbolConstructor: true,
    forRegistry: true,
    hostBindings: ["Reflect", "Proxy"],
    hostMembers: [["Reflect", "ownKeys"]],
  };
  writeFileSync(file, JSON.stringify(input) + "\n");
  return JSON.parse(execFileSync(process.env.COREJS, ["--ast", file], { encoding: "utf8" }));
}

function compare(body, expected, typeError = false) {
  const source = '"use strict";\n' + body;
  const out = [];
  const node = () =>
    vm.runInNewContext(source, { console: { log: (...args) => out.push(args.map(String).join(" ")) } });
  if (typeError) assert.throws(node, { name: "TypeError" });
  else node();
  assert.deepEqual(out, expected);
  const model = run(source);
  assert.equal(model.end, typeError ? "throw" : "normal", JSON.stringify(model));
  assert.equal(model.detail, typeError ? "TypeError" : "");
  assert.deepEqual(model.out, out);
}

compare(
  `
  const a = Symbol("same"), b = Symbol("same");
  const target = { hidden: 1 };
  const handler = {
    ownKeys(t) {
      if (this !== handler || t !== target) throw 1;
      return [b, "9", a, "1"];
    }
  };
  const p = new Proxy(target, handler);
  const all = Reflect.ownKeys(p);
  console.log(all.length, all[0] === b, all[1], all[2] === a, all[3]);
`,
  ["4 true 9 true 1"]
);

compare(
  `
  const target = { a: 0, b: 0 };
  let nested = false;
  const list = {
    get length() { console.log("length", this === list); return 2; },
    get 0() { nested = true; return Reflect.ownKeys(p)[1]; },
    1: "a"
  };
  const p = new Proxy(target, { ownKeys() { return nested ? ["a", "b"] : list; } });
  const keys = Reflect.ownKeys(p);
  console.log(keys[0], keys[1]);
`,
  ["length true", "b a"]
);

compare(
  `
  const marker = {};
  const list = { length: 3, 0: "x", 1: "x", get 2() { throw marker; } };
  const p = new Proxy({}, { ownKeys() { return list; } });
  try { Reflect.ownKeys(p); } catch (e) { console.log(e === marker); }
  const q = new Proxy({}, { ownKeys() { throw marker; } });
  try { Reflect.ownKeys(q); } catch (e) { console.log(e === marker); }
`,
  ["true", "true"]
);

for (const result of [
  "1",
  '["x", "x"]',
  '[Symbol.for("a"), Symbol.for("a")]',
  "[Symbol.iterator, Symbol.iterator]",
  '{ length: 2, 0: 1, get 1() { throw "too late"; } }',
  '[{ toString() { throw "converted"; } }]',
]) {
  compare(`Reflect.ownKeys(new Proxy({}, { ownKeys() { return ${result}; } }));`, [], true);
}
compare("Reflect.ownKeys(new Proxy({}, { ownKeys: 1 }));", [], true);
compare("Reflect.ownKeys(new Proxy([], { ownKeys() { return []; } }));", [], true);
compare(
  `
  const target = {};
  Object.defineProperty(target, Symbol("required"), { get() { throw "read"; } });
  Reflect.ownKeys(new Proxy(target, { ownKeys() { return []; } }));
`,
  [],
  true
);
compare(
  `
  const target = { key: 0 };
  const result = { length: 2, 0: "key", get 1() { Object.defineProperty(target, "locked", {}); return "extra"; } };
  Reflect.ownKeys(new Proxy(target, { ownKeys() { return result; } }));
`,
  [],
  true
);

for (const [result, reason] of [
  ["{ length: { valueOf() { return 0; } } }", "unsupported Proxy ownKeys length conversion"],
  ["{ length: 1025 }", "Proxy ownKeys result exceeds the modeled key limit"],
]) {
  const program = `Reflect.ownKeys(new Proxy({}, { ownKeys() { return ${result}; } }));`;
  const model = run(program);
  assert.equal(model.end, "unknown");
  assert.equal(model.detail, reason);
}
