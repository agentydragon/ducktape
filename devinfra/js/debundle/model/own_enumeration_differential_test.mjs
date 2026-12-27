import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../estree/acorn/parser.mjs";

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
compare(
  `const mixed = { field: "kept", [Symbol.iterator]: "ignored" };
  const entries = Object.entries(mixed);
  console.log(Object.keys(mixed)[0], Object.values(mixed)[0]);
  console.log(Object.keys(mixed).length, Object.values(mixed).length, entries.length, entries[0][0], entries[0][1]);`,
  ["field kept", "1 1 1 field kept"]
);

compare(
  `"use strict";
  const retained = {};
  const object = Object.create({ inherited: 9 });
  object[10] = 10;
  object[2] = 2;
  Object.defineProperty(object, "first", {
    get() {
      delete this.removed;
      this.added = 3;
      return retained;
    },
    enumerable: true
  });
  object.removed = 1;
  Object.defineProperty(object, "hidden", { value: 4 });
  const entries = Object.entries(object);
  const again = Object.entries(object);
  console.log(entries.length, entries[0][0], entries[0][1], entries[1][0], entries[2][0], entries[2][1] === retained);
  console.log(entries !== again, entries[0] !== again[0], entries[0] !== entries[1], again[3][0]);
  `,
  ["3 2 2 10 first true", "true true true added"]
);
