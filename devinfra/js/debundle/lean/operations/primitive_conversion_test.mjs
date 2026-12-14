import assert from "node:assert/strict";
import { test } from "node:test";
import { checkMovedResult } from "./moved_result.mjs";

function check(body, expected, reason) {
  return checkMovedResult({
    provider: `export const result = (() => { ${body} })();`,
    entry: `import { result } from "./provider.mjs";
      if (result !== ${JSON.stringify(expected)}) throw "wrong conversion";
      export { result };`,
    observe: async (url) => assert.equal((await import(url)).result, expected),
    failure: reason && { end: "stopped", reason },
  });
}

test("function addition observes the default hint and the original receiver", () =>
  check(
    `
      function f() {}
      f[Symbol.toPrimitive] = function (hint) { return this === f ? hint : "wrong"; };
      return f + "!";
    `,
    "default!",
    "an object is converted to a primitive"
  ));

test("inherited function stringification needs actual source text, even inside catch", () =>
  check(
    `
      function f() { /* retained */ }
      try { return f + "!"; } catch { return "caught"; }
    `,
    "function f() { /* retained */ }!",
    "an object is converted to a primitive"
  ));
