import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";
import { dump } from "../translation/parser.mjs";

function model(source) {
  return JSON.parse(
    execFileSync(process.env.EDITOR_BOUND_FUNCTIONS_TEST, {
      input: JSON.stringify(dump(source, { includeOpaqueCaptures: true })) + "\n",
      encoding: "utf8",
    })
  );
}

function native(source) {
  const out = [];
  vm.runInNewContext(source, { console: { log: (...args) => out.push(args.map(String).join(" ")) } });
  return out;
}

const source = `"use strict";
  const receiver = { name: "receiver" };
  function callback(a, b, c) {
    console.log(this === receiver, this.name, a, b, c);
  }
  const bound = callback.bind(receiver, "first", "second");
  const another = callback.bind(receiver, "first", "second");
  const caller = { name: "caller", call: bound };
  caller.call("last");
  console.log(typeof bound, bound.name, bound.length, bound === another);

  Object.defineProperty(callback, "name", { value: 42 });
  Object.defineProperty(callback, "length", { value: 2.9 });
  const renamed = callback.bind(receiver, "first");
  const saturated = callback.bind(receiver, "first", "second", "last");
  console.log(renamed.name + "!", renamed.length, saturated.length, bound.name, bound.length);

  const marker = {};
  Object.defineProperty(callback, "name", { get() { throw marker; } });
  try {
    callback.bind(receiver);
  } catch (error) {
    console.log(error === marker);
  }
  caller.call("again");
`;
const expected = [
  "true receiver first second last",
  "function bound callback 1 false",
  "bound ! 1 0 bound callback 1",
  "true",
  "true receiver first second again",
];
assert.deepEqual(native(source), expected);
assert.deepEqual(model(source), { out: expected });

for (const [fixture, output, refusal] of [
  ["console.log(typeof (() => {}).bind(null));", ["function"], /requires an ordinary function with own prototype/],
  [
    'function f() {} Object.defineProperty(f, "length", { value: 1 / 0 }); console.log(f.bind(null).length);',
    ["Infinity"],
    /unsupported length metadata/,
  ],
  [
    "function f(value) { this.value = value; } const Bound = f.bind(null, 7); console.log(new Bound().value);",
    ["7"],
    /bound function construction/,
  ],
]) {
  assert.deepEqual(native(fixture), output);
  assert.match(model(fixture).unknown, refusal);
}
