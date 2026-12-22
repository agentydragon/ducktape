import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { movedLeaf, certify, previewAfterRefusal, stageMove, strictRefusal } from "../../check_move.mjs";

const tag = 'const tag = "y";';
const source = [
  "const events = {};",
  "function record(value) { events.firstEvent = value; }",
  'record("x");',
  tag,
  "export { events, tag };",
].join("\n");

test("an unanswered hook stops the literal crossing at different binding states", () => {
  const { entry, operation, out } = stageMove(['hook("x");', tag, "export { tag };"].join("\n"), [1], movedLeaf);
  const verdict = strictRefusal([entry, operation, out]);
  assert.equal(verdict.reference.reason, "unsupported host reference hook");
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "hook" });
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 0 and 1/);
  execFileSync(process.env.HOST_STOP_EVIDENCE, ["literal", entry, operation, "tag"]);
});

test("the public alias resolves to the same cell at the unanswered hook", () => {
  const { entry, operation, out } = stageMove(
    ['hook("x");', tag, "export { tag as answer };"].join("\n"),
    [1],
    movedLeaf
  );
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "hook" });
  execFileSync(process.env.HOST_STOP_EVIDENCE, ["literal", entry, operation, "answer"]);

  // These deployments cannot read the tag during the call. The callback
  // control below hands the host a closure that can read it.
  const normal = path.join(path.dirname(entry), "return.mjs");
  const abrupt = path.join(path.dirname(entry), "throw.mjs");
  writeFileSync(normal, "globalThis.hook = x => console.log(x);");
  writeFileSync(abrupt, "globalThis.hook = x => { console.log(x); throw new RangeError(); };");
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file, normal), { output: "x\n", exports: { answer: "y" } });
    assert.deepEqual(observeModule(file, abrupt), { output: "x\n", error: "RangeError" });
  }
});

test("a normal startup cannot certify advancing a literal across an effectful call", () => {
  const { entry, operation, out } = stageMove(source, [3], movedLeaf);
  const verdict = strictRefusal([entry, operation, out]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.ok(verdict.allOutcomesFailure);
});

test("splitting at the local write preserves both normal startup and a throwing setter", () => {
  const { entry, operation, out } = stageMove(source, [0, 1, 2], movedLeaf);
  const verdict = certify(entry, operation, out);
  assert.equal(verdict.hostPromises, undefined);
  const preload = path.join(path.dirname(entry), "throw.mjs");
  writeFileSync(
    preload,
    'Object.defineProperty(Object.prototype, "firstEvent", { set() { throw new RangeError(); } });'
  );
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { events: { firstEvent: "x" }, tag: "y" } });
    assert.deepEqual(observeModule(file, preload), { output: "", error: "RangeError" });
  }
});

test("a hook can call back before the literal binding is initialized", () => {
  const call = "hook(() => tag);";
  const { entry, operation, out } = stageMove([call, tag].join("\n"), [1], movedLeaf);
  strictRefusal([entry, operation, out]);
  const preload = path.join(path.dirname(entry), "invoke.mjs");
  const reversed = path.join(path.dirname(entry), "reversed.mjs");
  writeFileSync(preload, "globalThis.hook = read => console.log(read());");
  writeFileSync(reversed, [tag, call].join("\n"));
  assert.deepEqual(observeModule(entry, preload), { output: "", error: "ReferenceError" });
  assert.deepEqual(observeModule(reversed, preload), { output: "y\n", exports: {} });
});
