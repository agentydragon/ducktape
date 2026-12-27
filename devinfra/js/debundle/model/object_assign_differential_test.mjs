import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../estree/acorn/parser.mjs";

function model(source) {
  return JSON.parse(
    execFileSync(process.env.OBJECT_ASSIGN_TEST, {
      input: JSON.stringify(dump(source, { includeOpaqueCaptures: true })) + "\n",
      encoding: "utf8",
    })
  );
}

function compare(source, expected) {
  const out = [];
  const result = { out };
  try {
    vm.runInNewContext(source, { console: { log: (...args) => out.push(args.map(String).join(" ")) } });
  } catch (error) {
    result.threw = error.name;
  }
  assert.deepEqual(result, expected);
  assert.deepEqual(model(source), result);
}

compare(
  `"use strict";
  let calls = "";
  const later = { last: "last" };
  const target = Object.create({
    set first(value) {
      calls += "S";
      this.received = value;
      later.added = "later";
    },
  });
  const source = {
    get first() {
      calls += "A";
      delete this.deleted;
      Object.defineProperty(this, "hidden", { enumerable: false });
      this.added = "first source";
      return Object.assign({}, { value: 7 }).value;
    },
    get deleted() { calls += "D"; return 0; },
    get hidden() { calls += "H"; return 0; },
    get next() { calls += "B"; return 9; },
  };
  const result = Object.assign(target, undefined, source, null, later);
  console.log(result === target, Object.assign(target) === target, target.received, target.next);
  console.log(target.last, target.added, "deleted" in target, "hidden" in target, calls);
  `,
  { out: ["true true 7 9", "last later false false ASB"] }
);

compare(
  `"use strict";
  const marker = {};
  let calls = "";
  const target = {};
  try {
    Object.assign(target, {
      before: 1,
      get first() { calls += "A"; throw marker; },
      get later() { calls += "B"; return 2; },
    });
  } catch (reason) {
    console.log(reason === marker, target.before, "later" in target, calls);
  }
  console.log(Object.assign({}, { after: 3 }).after);
  `,
  { out: ["true 1 false A", "3"] }
);

compare(
  `"use strict";
  const marker = {};
  let calls = "";
  const target = {
    set first(value) { calls += "S"; this.received = value; throw marker; },
  };
  try {
    Object.assign(target, {
      get first() { calls += "A"; return 7; },
      get later() { calls += "B"; return 0; },
    });
  } catch (reason) {
    console.log(reason === marker, target.received, "later" in target, calls);
  }
  console.log(Object.assign({}, { after: 3 }).after);
  `,
  { out: ["true 7 false AS", "3"] }
);

const readOnly = `"use strict";
const target = {};
Object.defineProperty(target, "locked", { value: 1 });
const source = {
  get before() { console.log("before"); return 2; },
  get locked() { console.log("locked"); return 3; },
  get later() { console.log("later"); return 4; },
};
`;
compare(
  readOnly +
    `try {
      Object.assign(target, source);
      console.log("accepted");
    } catch {
      console.log(target.before, target.locked, "later" in target);
    }`,
  { out: ["before", "locked", "2 1 false"] }
);
compare(readOnly + "Object.assign(target, source);", { out: ["before", "locked"], threw: "TypeError" });

assert.match(model("Object.assign(7, {});").unknown, /needs a modeled target object/);
for (const source of ['Object.assign({}, "boxed");', "Object.assign({}, Object);"]) {
  assert.match(model(source).unknown, /needs a modeled source object/);
}
assert.match(
  model("Object.assign({}, { [Symbol.iterator]: 1 });").unknown,
  /symbol property keys cross the opaque host boundary/
);
