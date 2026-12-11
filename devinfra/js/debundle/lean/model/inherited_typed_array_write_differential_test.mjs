import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const keys = ["0", "1", "-0", "-1", "1.5", "01", "name"];
const node = keys.map((key) => {
  const view = new Uint8Array(1);
  const child = Object.create(Object.create(view));
  child[key] = 9;
  assert.equal(view[0], 0);
  return `${key} ${Object.hasOwn(child, key)}`;
});
const model = execFileSync(process.env.TYPED_ARRAY_WRITE_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
