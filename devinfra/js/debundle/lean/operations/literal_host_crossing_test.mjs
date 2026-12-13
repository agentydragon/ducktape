import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { stageMove, strictRefusal } from "./check_move.mjs";
import { certifyWindow, windowFlags } from "./exchange_checks.mjs";

const log = 'console.log("x");';
const tag = 'const tag = "y";';
const source = [log, tag, "export { tag };"].join("\n");

test("a normal Window startup cannot certify advancing a literal across a logger", () => {
  const { entry, operation, out } = stageMove(source, [1]);
  const verdict = strictRefusal([...windowFlags(out), entry, operation, out]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.ok(verdict.allOutcomesFailure);
});

test("splitting at the logger preserves both normal startup and a throwing host", () => {
  const { entry, operation, out } = stageMove(source, [0]);
  const verdict = certifyWindow(entry, operation, out);
  assert.equal(verdict.hostPromises, undefined);
  const preload = path.join(path.dirname(entry), "throw.mjs");
  writeFileSync(preload, "console.log = () => { throw new RangeError(); };");
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "x\n", exports: { tag: "y" } });
    assert.deepEqual(observeModule(file, preload), { output: "", error: "RangeError" });
  }
});

test("a logger can call back before the literal binding is initialized", () => {
  const call = "console.log(() => tag);";
  const { entry, operation, out } = stageMove([call, tag].join("\n"), [1]);
  strictRefusal([...windowFlags(out), entry, operation, out]);
  const preload = path.join(path.dirname(entry), "invoke.mjs");
  const reversed = path.join(path.dirname(entry), "reversed.mjs");
  writeFileSync(preload, "const log = console.log; console.log = read => log(read());");
  writeFileSync(reversed, [tag, call].join("\n"));
  assert.deepEqual(observeModule(entry, preload), { output: "", error: "ReferenceError" });
  assert.deepEqual(observeModule(reversed, preload), { output: "y\n", exports: {} });
});
