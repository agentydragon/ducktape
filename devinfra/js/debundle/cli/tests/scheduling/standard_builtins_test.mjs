// `ecmascript` promises that built-in objects start with their standard
// content. Without it, nothing is known about them: a page may have changed
// them before the program starts.
import assert from "node:assert/strict";
import { test } from "node:test";
import { certifyEquivalence, movedLeaf, stageMove, standardBuiltins } from "../../check_move.mjs";

const ecmascript = standardBuiltins;

// Exchange the last two rows by moving every other row out of the entry.
function exchange(rows) {
  const units = rows.map((_, i) => i).filter((i) => i !== rows.length - 2);
  const { entry, operation, out } = stageMove([...rows, "export { first, second };"].join("\n"), units, movedLeaf);
  return [entry, operation, out];
}

function refuses(rows, flags) {
  const verdict = certifyEquivalence([...flags, ...exchange(rows)], 1);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
}

for (const [name, rows] of [
  ...[
    ["Object.prototype", "isPrototypeOf", "propertyIsEnumerable"],
    ["Array.prototype", "copyWithin", "fill"],
    ["Function.prototype", "name", "length"],
    ["Map.prototype", "get", "has"],
    ["Set.prototype", "add", "has"],
  ].map(([owner, first, second]) => [
    `own properties of ${owner}`,
    [`const held = ${owner};`, `const first = held.${first};`, `const second = held.${second};`],
  ]),
  // `first` would read `second` too early if the test went the other way.
  ...["Object.isExtensible(held)", "!Object.isFrozen(held)", "!Object.isSealed(held)"].map((check) => [
    check,
    ["const held = Set.prototype;", `const first = ${check} ? "a" : second;`, 'const second = "y";'],
  ]),
  [
    "a computed key",
    ["const held = Function.prototype;", "const first = { [held.name]: 1 };", "const second = { [held.name]: 2 };"],
  ],
]) {
  test(`${name}: known only with the promise`, () => {
    refuses(rows, []);
    const verdict = certifyEquivalence([...ecmascript, ...exchange(rows)]);
    assert.equal(verdict.hostPromisesUsed, true);
  });
}

test("an unknown call may change a built-in object", () =>
  refuses(
    [
      "const held = Object.prototype;",
      "external();",
      "const first = held.isPrototypeOf;",
      "const second = held.propertyIsEnumerable;",
    ],
    ecmascript
  ));

test("own properties of the program's objects need no promise", () => {
  certifyEquivalence(exchange(["const held = { a: 1, b: 2 };", "const first = held.a;", "const second = held.b;"]));
});
