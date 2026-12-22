import assert from "node:assert/strict";
import { test } from "node:test";
import { checkMovedResult } from "../../moved_result.mjs";

function move(body, observe, failure, value = "Promise.resolve(42)") {
  return checkMovedResult({
    provider: `export const p = ${value};`,
    entry: `import { p } from "./provider.mjs";
      export const result = (() => { ${body} })();
      export { p };`,
    move: {
      source: "entry.mjs",
      target: "result.mjs",
      units: [1],
      importOrder: ["provider.mjs"],
      imports: { "entry.mjs": ["provider.mjs", "result.mjs"] },
    },
    observe,
    failure,
  });
}

test("Promise.resolve reads constructor on each call and reuses the imported Promise", async () => {
  await move(
    `
    let log = "";
    const marker = {};
    const other = new Promise(() => {});
    Object.defineProperty(p, "then", { get() { throw "unexpected then"; } });
    Object.defineProperty(p, "constructor", { get() {
      log += "get ";
      if (Promise.resolve(other) !== other) throw "wrong nested result";
      if (log !== "get ") throw marker;
      return Promise;
    } });
    const same = Promise.resolve(p);
    if (same !== p) throw "wrong Promise";
    log += "returned ";
    let caught;
    try { Promise.resolve(p); } catch (error) { caught = error; log += "caught"; }
    Promise.reject(p).catch(() => {});
    if (caught !== marker || log !== "get returned get caught") throw "wrong exception";
    return { log, same, marker, caught };
    `,
    async (url) => {
      const { p, result } = await import(url);
      assert.equal(result.log, "get returned get caught");
      assert.equal(result.same, p);
      assert.equal(result.caught, result.marker);
    }
  );
});

test("a moved resolve call adopts an imported thenable after setup", async () => {
  await move(
    `
    let ready = false;
    const result = Promise.resolve(p).then(v => [ready, v]);
    ready = true;
    return result;
    `,
    async (url) => assert.deepEqual(await (await import(url)).result, [true, 17]),
    undefined,
    "{value: 17, then(resolve) { resolve(this.value); }}"
  );
});

test("an uncaught constructor getter throw prevents publication", async () => {
  await move(
    `
    Object.defineProperty(p, "constructor", { get() { throw p; } });
    return Promise.resolve(p);
    `,
    async (url) => {
      const { p } = await import(new URL("./provider.mjs", url));
      // Keep the thrown Promise out of any async return that would adopt it.
      let caught;
      try {
        await import(url);
      } catch (error) {
        caught = error;
      }
      assert.equal(caught, p);
    },
    { end: "threw" }
  );
});

for (const [label, value, constructor] of [
  ["different constructor", "Promise.resolve(42)", "{ value: undefined }"],
  ["prototype lookalike", "Object.create(Object.getPrototypeOf(Promise.resolve(0)))", "{ get() { throw 17; } }"],
]) {
  test(`Promise.resolve requires ordinary resolution for a ${label}`, async () => {
    await move(
      `
      let log = "";
      Object.defineProperty(p, "constructor", ${constructor});
      Object.defineProperty(p, "then", { get() { log += "then"; } });
      const resolved = Promise.resolve(p);
      if (resolved === p || log !== "then") throw "wrong lookup";
      return [resolved === p, log];
      `,
      async (url) => assert.deepEqual((await import(url)).result, [false, "then"]),
      undefined,
      value
    );
  });
}
