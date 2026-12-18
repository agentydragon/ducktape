import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("the strict batch publishes the owners and live names chosen by the YAML", async () => {
  const root = path.join(import.meta.dirname, "fixtures/cli/scalar_authored");
  const out = process.env.TEST_TMPDIR;
  execFileSync(process.env.SCALAR_AUTHORED, [root, out], { stdio: "inherit" });
  const read = async (name) => ({ ...(await import(pathToFileURL(path.join(out, "emitted", name)))) });
  assert.deepEqual(await read("main.mjs"), { result: 14 });
  assert.deepEqual(await read("main/pair.mjs"), { a: 2, c: 9 });
  assert.deepEqual(await read("main/middle.mjs"), { b: 3 });
});
