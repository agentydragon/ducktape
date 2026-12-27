import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../estree/acorn/parser.mjs";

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
  const receiver = {};
  function callback(first, last) {
    this.result = String.fromCharCode(first, last);
    throw this;
  }
  try {
    callback.apply(receiver, { length: 2, 0: 66, 1: 65 });
  } catch (error) {
    console.log(error === receiver, receiver.result);
  }`,
  ["true BA"]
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

compare(
  `function f(a, b) { console.log(a, b); }
   f.apply(null, { length: "2", 0: "a", 1: "b" });
   f.apply(null, { length: true, 0: 7, get 1() { throw 8; } });
   f.apply(null, { get 0() { throw 9; } });`,
  ["a b", "7 undefined", "undefined undefined"]
);

compare(
  `"use strict";
  const marker = {};
  function f() { console.log("unexpected target"); }
  const length = { valueOf() { throw marker; } };
  try { f.apply(null, { length, get 0() { console.log("unexpected index"); } }); }
  catch (e) { console.log(e === marker); }`,
  ["true"]
);

compare(
  `"use strict";
  const receiver = {};
  function target(a) { console.log("target", this === receiver, a); }
  const length = {
    get valueOf() {
      console.log("method", this === length);
      return function() { console.log("convert", this === length); return "1.9"; };
    },
    toString() { throw 9; }
  };
  const list = {
    get length() { console.log("length"); return length; },
    get 0() { console.log("index"); return 7; },
    get 1() { throw 10; }
  };
  target.apply(receiver, list);`,
  ["length", "method true", "convert true", "index", "target true 7"]
);

compare(
  `function target(a) { console.log(a); }
  const length = {
    valueOf() { console.log("valueOf"); return {}; },
    get toString() { console.log("fallback"); return function() { return this === length ? 1 : 0; }; }
  };
  target.apply(null, { length, 0: "ok" });
  try { target.apply(null, { length: { valueOf: 0, toString() { return {}; } } }); }
  catch (e) { console.log("invalid", typeof e); }`,
  ["valueOf", "fallback", "ok", "invalid object"]
);

compare(
  `function target(a) { console.log(a); }
  const length = {
    valueOf() {
      this.toString = function() { return "1"; };
      return this;
    },
    toString() { throw 17; }
  };
  target.apply(null, { length, 0: 6 });
  target.apply(null, { length: { valueOf() { return -5; } }, get 0() { throw 1; } });`,
  ["6", "undefined"]
);

function abrupt(length) {
  return `function f() { console.log("called"); }
    const list = {
      get length() { console.log("length"); return ${length}; },
      get 0() { console.log("first"); throw 17; },
      get 1() { console.log("second"); }
    };
    try { f.apply(null, list); } catch (e) { console.log("caught", e); }
    console.log("after");`;
}

const prefix = ["length", "first", "caught 17", "after"];
for (const length of [32768, 32769, 1000000]) {
  compare(abrupt(length), prefix);
}

// At the same evaluator budget, a huge length reaches a throwing getter,
// while traversing its entire list of holes runs out of fuel.
compare(abrupt("{ valueOf() { return 1000000; } }"), prefix);
assert.deepEqual(model("function f() {} f.apply(null, { length: { valueOf() { return 1000000; } } });"), {
  fuelExhausted: true,
});
assert.deepEqual(model(abrupt(Number.MAX_SAFE_INTEGER)), { out: prefix });
assert.deepEqual(model("function f() {} f.apply(null, { length: 9007199254740991 });"), { fuelExhausted: true });

compare(
  `function f(a) { console.log(a); }
  f.apply(null, { length: 1.9, 0: 7, get 1() { throw 1; } });
  f.apply(null, { length: -1, get 0() { throw 2; } });`,
  ["7", "undefined"]
);
