import assert from "node:assert/strict";
import { once } from "node:events";
import { Session } from "node:inspector/promises";
import { test } from "node:test";

test("console inspection distinguishes a WeakSet even with a record prototype and own keys", async () => {
  const key = {};
  const set = new WeakSet([key]);
  Object.setPrototypeOf(set, Object.prototype);
  set.n = 1;
  const record = { n: 1 };
  assert.deepEqual(Object.getOwnPropertyDescriptors(set), Object.getOwnPropertyDescriptors(record));
  assert.equal(WeakSet.prototype.has.call(set, key), true);

  const session = new Session();
  session.connect();
  try {
    await session.post("Runtime.enable");
    const event = once(session, "Runtime.consoleAPICalled");
    console.log(record, set);
    const [{ params }] = await event;
    assert.deepEqual(
      params.args.map((arg) => arg.subtype),
      [undefined, "weakset"]
    );
  } finally {
    session.disconnect();
  }
});
