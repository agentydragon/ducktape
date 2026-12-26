import assert from "node:assert/strict";
import { test } from "node:test";
import { checkMovedResult, providerResultMove } from "../../moved_result.mjs";

function split(body, check, observe, failure) {
  return checkMovedResult({
    move: providerResultMove,
    provider: `export const result = (() => { ${body} })();`,
    entry: `import { result } from "./provider.mjs";
      ${check}
      export { result };`,
    observe,
    failure,
  });
}

test("invalid callbacks throw after length but before indexed reads or species", async () => {
  await split(
    `
    let log = "";
    let borrowed, mapped;
    const receiver = {
      check: [].some,
      get length() { log += "length "; return "4294967296"; },
      get 0() { log += "index "; }
    };
    try { receiver.check({}); } catch (e) { borrowed = e; log += "caught "; }
    const items = [1];
    Object.defineProperty(items, "constructor", { get() { log += "constructor "; } });
    Object.defineProperty(items, "0", { get() { log += "index "; } });
    try { items.map(null); } catch (e) { mapped = e; log += "mapped"; }
    return { log, borrowed, mapped };
    `,
    'if (result.log !== "length caught mapped") throw "wrong order";',
    async (url) => {
      const { result } = await import(url);
      assert.equal(result.log, "length caught mapped");
      assert.ok(result.borrowed instanceof TypeError);
      assert.ok(result.mapped instanceof TypeError);
    }
  );
});

test("the length getter and callback propagate the original thrown object", async () => {
  await split(
    `
    const marker = {};
    let fromLength, fromCallback;
    const receiver = { check: [].every, get length() { throw marker; } };
    try { receiver.check(); } catch (e) { fromLength = e; }
    try { [marker].some(item => { throw item; }); } catch (e) { fromCallback = e; }
    return { marker, fromLength, fromCallback };
    `,
    'if (result.fromLength !== result.marker || result.fromCallback !== result.marker) throw "wrong exception";',
    async (url) => {
      const { result } = await import(url);
      assert.equal(result.fromLength, result.marker);
      assert.equal(result.fromCallback, result.marker);
    }
  );
});

test("an uncaught missing callback prevents graph publication", async () => {
  await split("return [].every();", "", (url) => assert.rejects(import(url), TypeError), {
    end: "stopped",
    cause: "engine_error",
  });
});

test("a throw from object length conversion wins over an invalid callback", async () => {
  await split(
    `
    const receiver = { check: [].some, length: { valueOf() { throw 17; } } };
    try { receiver.check(null); } catch (e) { return e; }
    `,
    'if (result !== 17) throw "wrong throw";',
    async (url) => assert.equal((await import(url)).result, 17)
  );
});

for (const method of ["map", "filter", "reduce", "forEach", "some", "every"]) {
  test(`${method} runs the length getter and conversion before rejecting the callback`, async () => {
    await split(
      `
      let log = "";
      const marker = {};
      const length = {
        get valueOf() {
          log += "get ";
          return function () {
            if (this !== length) throw "wrong receiver";
            log += "call ";
            throw marker;
          };
        }
      };
      const receiver = {
        check: [].${method},
        get length() { log += "length "; return length; },
        get 0() { log += "index "; }
      };
      try { receiver.check(null); } catch (e) {
        if (e !== marker) throw "wrong exception";
        log += "caught";
      }
      return log;
      `,
      'if (result !== "length get call caught") throw "wrong order";',
      async (url) => assert.equal((await import(url)).result, "length get call caught")
    );
  });
}

test("successful length conversion does not enable traversal of non-Arrays", async () => {
  await split(
    `
    const receiver = { check: [].some, length: { valueOf() { return 1; } }, 0: 7 };
    return receiver.check(item => item === 7);
    `,
    'if (!result) throw "wrong result";',
    async (url) => assert.equal((await import(url)).result, true),
    { end: "stopped", cause: "reference_world", reason: "unsupported array receiver, callback or species constructor" }
  );
});
