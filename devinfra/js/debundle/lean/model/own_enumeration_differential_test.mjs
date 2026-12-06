import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../translation/parser.mjs";

function model(source) {
  return JSON.parse(
    execFileSync(process.env.OWN_ENUMERATION_TEST, {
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
  const object = Object.create({ inherited: "skip" });
  object.second = 2;
  object[10] = 10;
  object[2] = 2;
  Object.defineProperty(object, "hidden", { value: 1 });
  Object.defineProperty(object, "getter", { enumerable: true, get() { throw "getter ran"; } });
  const keys = Object.keys(object);
  console.log(keys.length, keys[0], keys[1], keys[2], keys[3], keys !== Object.keys(object));
  console.log(Object.keys({}).length, Object.values({}).length);
  `,
  ["4 2 10 second getter true", "0 0"]
);

compare(
  `"use strict";
  let calls = "";
  const retained = {};
  const object = {
    get first() {
      calls += "A";
      delete this.deleted;
      Object.defineProperty(this, "hidden", { enumerable: false });
      this.added = "skip";
      return Object.values({ nested: "first" })[0];
    },
    get deleted() { calls += "D"; return "skip"; },
    get hidden() { calls += "H"; return "skip"; },
    get last() { calls += "B"; return retained; },
  };
  const values = Object.values(object);
  console.log(values.length, values[0], values[1] === retained, calls);
  `,
  ["2 first true AB"]
);

compare(
  `"use strict";
  const marker = {};
  let calls = "";
  const object = {
    get first() { calls += "A"; throw marker; },
    get last() { calls += "B"; return 0; },
  };
  try {
    Object.values(object);
  } catch (error) {
    console.log(error === marker, calls);
  }
  console.log(Object.keys({ after: true })[0]);
  `,
  ["true A", "after"]
);

for (const source of ["Object.keys(7);", "Object.values(Object);", "Object.keys({}, 1);"]) {
  assert.match(model(source).unknown, /requires one modeled object/);
}
assert.match(
  model("Object.values({ [Symbol.iterator]: 1 });").unknown,
  /symbol property keys cross the opaque host boundary/
);
