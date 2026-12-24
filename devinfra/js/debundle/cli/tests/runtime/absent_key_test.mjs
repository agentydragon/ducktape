import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { certifyEquivalence, movedLeaf, stageMove, strictRefusal } from "../../check_move.mjs";

const absent = (...keys) => keys.flatMap((key) => ["--host-promise", `object-prototype-own-absent:${key}`]);

// Move the last row, with everything it reads, to a module that runs before the row above it.
function swapLast(context, first, second, flags, status) {
  const rows = [...context, first, second];
  const { entry, operation, out } = stageMove(
    [...rows, "export { first, second };"].join("\n"),
    [...context.keys(), rows.length - 1],
    movedLeaf
  );
  certifyEquivalence([...flags, entry, operation, out], status);
  return { entry, out };
}

// Run the two rows in both orders on a page that changed Object.prototype first.
function onPage(context, first, second, change) {
  const { entry } = stageMove("", [], movedLeaf);
  const page = path.join(path.dirname(entry), "page.mjs");
  writeFileSync(page, change);
  return [
    [first, second],
    [second, first],
  ].map((rows) => {
    writeFileSync(entry, [...context, ...rows, "export { first, second };"].join("\n"));
    return observeModule(entry, page);
  });
}

const box = ["const box = { n: 1 };"];
const countingGetters = `
  let reads = 0;
  for (const key of ["a", "b"])
    Object.defineProperty(Object.prototype, key, { get: () => reads++, set() {} });
`;
const getterThatAddsB = `
  Object.defineProperty(Object.prototype, "a", { get() { Object.prototype.b = 1; return 0; }, set() {} });
`;

for (const [name, context, first, second, page, flags] of [
  ["two reads", box, "const first = box.a;", "const second = box.b;", countingGetters, []],
  ["two reads in operators", box, "const first = box.a + 1;", "const second = box.b + 1;", countingGetters, []],
  ["a read and a presence test", box, "const first = box.a;", 'const second = "b" in box;', getterThatAddsB, []],
  [
    "two reads of an object from Object.create",
    ["const box = Object.create(Object.prototype);"],
    "const first = box.a;",
    "const second = box.b;",
    countingGetters,
    ["--host-promise", "ecmascript"],
  ],
]) {
  test(`${name} of missing keys need a promise for each key`, () => {
    const [original, swapped] = onPage(context, first, second, page);
    assert.notDeepEqual(swapped, original);
    for (const keys of [[], ["a"], ["b"]]) swapLast(context, first, second, [...flags, ...absent(...keys)], 1);
    const { entry, out } = swapLast(context, first, second, [...flags, ...absent("a", "b")], 0);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

for (const row of [
  "const v = o.f1;",
  "const v = o.f1 + 1;",
  "const v = o.f1 ? 1 : 2;",
  "const v = p.x ? 1 : o.f1;",
  "const v = o.c.f1;",
  "const v = alias.f1;",
  "p.x = o.f1;",
]) {
  test(`a getter that \`${row}\` calls can read a later binding`, () => {
    const context = ["const o = { f: () => tag, c: { f: () => tag } };", "const alias = o;", "const p = { x: 0 };"];
    const tag = 'const tag = "y";';
    const { entry, operation, out } = stageMove([...context, row, tag, "export { tag };"].join("\n"), [4], movedLeaf);
    strictRefusal([entry, operation, out]);
    certifyEquivalence([entry, operation, out], 1);

    const page = path.join(path.dirname(entry), "page.mjs");
    writeFileSync(page, 'Object.defineProperty(Object.prototype, "f1", { get() { return this.f(); }, set() {} });');
    assert.deepEqual(observeModule(entry, page), { output: "", error: "ReferenceError" });
    writeFileSync(entry, [...context, tag, row, "export { tag };"].join("\n"));
    assert.deepEqual(observeModule(entry, page), { output: "", exports: { tag: "y" } });
  });
}

test("a computed key that a realm object holds is not known", () => {
  const context = ["const P = Function.prototype;"];
  const rows = ["const first = { [P.name]: 1 };", "const second = { [P.name]: 2 };"];
  swapLast(context, ...rows, ["--host-promise", "ecmascript"], 1);
  const page = 'let n = 0; Object.defineProperty(Function.prototype, "name", { get: () => `k${n++}` });';
  const [original, swapped] = onPage(context, ...rows, page);
  assert.notDeepEqual(swapped, original);
});

test("own properties need no promise", () => {
  swapLast(["const box = { a: 1, b: 2 };"], "const first = box.a;", "const second = box.b;", [], 0);
});
