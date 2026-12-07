import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../translation/parser.mjs";

function model(source) {
  return JSON.parse(
    execFileSync(process.env.APPLY_ARRAY_LIKE_TEST, {
      input: JSON.stringify(dump(source, { includeOpaqueCaptures: true })) + "\n",
      encoding: "utf8",
    })
  );
}

function compare(source, expected) {
  const out = [];
  vm.runInNewContext(source, { console: { log: (...args) => out.push(args.map(String).join(" ")) } });
  assert.deepEqual(out, expected);
  assert.deepEqual(model(source), { out });
}

compare(
  `"use strict";
  function callback(a, b, c) { console.log(this.name, a, b, c); }
  const receiver = { name: "bound receiver" };
  const list = {
    get length() { console.log("length"); return 2; },
    get 0() { console.log("first"); return "A"; },
    get 1() { console.log("second"); return "B"; },
  };
  callback.apply(receiver, list);
  const sparse = Object.create({ 1: "inherited" });
  sparse[0] = "own";
  sparse.length = 3;
  callback.apply(receiver, sparse);
  callback.apply(receiver, null);
  callback.apply(receiver, undefined);
  `,
  [
    "length",
    "first",
    "second",
    "bound receiver A B undefined",
    "bound receiver own inherited undefined",
    "bound receiver undefined undefined undefined",
    "bound receiver undefined undefined undefined",
  ]
);

compare(
  `"use strict";
  function callback() {}
  const invalid = { apply: callback.apply };
  const list = {
    get length() { console.log("read length"); return 1; },
    get 0() { console.log("read item"); return 1; },
  };
  try {
    invalid.apply(null, list);
  } catch (error) {
    console.log("caught", typeof error);
  }
  `,
  ["caught object"]
);

compare(
  `"use strict";
  const marker = {};
  function callback(value) {
    if (value === marker) throw marker;
    console.log("called");
  }
  const list = { length: 2, get 0() { throw marker; }, get 1() { console.log("read item"); } };
  try { callback.apply(null, list); } catch (error) { console.log(error === marker); }
  try { callback.apply(null, [marker]); } catch (error) { console.log(error === marker); }
  callback.apply(null, null);
  `,
  ["true", "true", "called"]
);

compare(
  `"use strict";
  const target = {};
  const source = { value: 7 };
  const list = {
    get length() { console.log("assign length"); return 2; },
    get 0() { console.log("assign target"); return target; },
    get 1() { console.log("assign source"); return source; },
  };
  const result = Object.assign.apply(null, list);
  console.log(result === target, target.value);
  console.log(String.fromCharCode.apply(null, { 0: 65, 1: 0x10042, length: 2 }));
  `,
  ["assign length", "assign target", "assign source", "true 7", "AB"]
);

const refused = model(`function f() {}
  const list = { length: "2", get 0() { console.log("read item"); } };
  f.apply(null, list);`);
assert.deepEqual(refused.out, []);
assert.match(refused.unknown, /unsupported apply length conversion/);
