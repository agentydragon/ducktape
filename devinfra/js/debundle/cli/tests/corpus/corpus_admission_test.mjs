import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSpec } from "../../cli_fixture.mjs";

test("a pinned loader can request its own entry after extraction without changing the namespace", async () => {
  const { out } = runSpec("admission_context");
  const url = pathToFileURL(path.join(out, "entry.mjs"));
  const ns = await import(url);
  assert.equal(ns.here(), url.href);
  assert.equal(ns.value, "ok");
  assert.equal(await ns.again(), ns);
  assert.equal(typeof ns.vendor, "function");
});

test("indirect eval and Function in a deferred reader do not run at startup", async () => {
  const { importOutput } = runSpec("admission_context", { entry: "indirect.mjs" });
  const ns = await importOutput();
  assert.equal(ns.value, "ok");
  assert.equal(ns.reader(), 4);
});

test("an eager indirect eval needs the actual global binding", () => {
  const { verdict } = runSpec("admission_context", { entry: "eager.mjs", expected: 1 });
  assert.deepEqual(verdict.reference.unansweredHostRef, { kind: "binding", name: "eval" });
});

test("renaming cannot hide a reference by spelling inside direct eval", () => {
  const { verdict } = runSpec("admission_context", { entry: "direct.mjs", flags: ["--renames=on"], expected: 1 });
  assert.match(verdict.reason, /direct `eval`/);
});

test("with in a deferred body is still a module syntax error", () => {
  const { verdict } = runSpec("admission_context", { entry: "with.js", expected: 1 });
  assert.match(verdict.reason, /with statement is forbidden in strict modules/);
});

test("moving a top-level import.meta.env read needs absence in every module", async () => {
  const { verdict } = runSpec("admission_context", { entry: "env.mjs", expected: 1 });
  assert.match(verdict.reason, /uses import\(\) or import\.meta and must stay/);
  // TODO: carry the absent-env premise through strict lowering of a moved
  // import.meta.env read. The source namespace has the key even when its value is undefined.
  const attempt = runSpec("admission_context", {
    entry: "env.mjs",
    expected: 1,
    ecmascript: true,
    flags: ["--host-promise", "import-meta-absent-env"],
  });
  assert.match(attempt.verdict.reason, /requires source-module or method context/);
  const ns = await import(pathToFileURL(attempt.entry));
  assert.ok(Object.hasOwn(ns, "value"));
  assert.equal(ns.value, undefined);
});

// TODO: Prove that a deferred computed import keeps its referrer and request
// when only value moves. Then certify lazy.mjs and call load("./lazy.mjs")
// on the emitted entry to check that it returns its own namespace.
test("a deferred import can request the original module itself", async () => {
  const { entry, verdict } = runSpec("admission_context", { entry: "lazy.mjs", expected: 1 });
  const ns = await import(entry);
  assert.equal(await ns.load("./lazy.mjs"), ns);
  assert.match(verdict.reason, /reference startup stopped at schedule position 1: opaque code/);
});

test("an eager computed import starts the request during initialization", async () => {
  const { entry, verdict } = runSpec("admission_context", { entry: "request.mjs", expected: 1 });
  const { pending } = await import(entry);
  assert.equal((await pending).marker, "loaded");
  assert.match(verdict.reason, /reference startup stopped at schedule position 2: opaque code/);
});

test("direct and computed registry keys store the same callback until after the write", async () => {
  const { entry, importOutput } = runSpec("admission_callbacks", { entry: "records.mjs" });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual([api.duringConstruction, api.invocations, api.result], [0, 1, 42]);
    assert.equal(api.direct.read, api.computed.read);
    assert.equal(api.direct.read.run(), 42);
    assert.equal(api.invocations, 2);
  }
});

test("extracting the callback invocation before the write changes its result", () => {
  const { verdict } = runSpec("admission_callbacks", { entry: "records.mjs", config: "early.yaml", expected: 1 });
  assert.equal(verdict.refusal.operation, 1);
  assert.equal(verdict.refusal.blocker, "schedule-proof");
});

test("a helper reading the intrinsic function source stops startup before publication", () => {
  const { verdict } = runSpec("admission_function_source", { flags: ["--renames=on"], expected: 1 });
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "unimplemented host function %Function.prototype.toString%");
});

test("a helper calling an own toString keeps its receiver after the move", async () => {
  const { importOutput } = runSpec("admission_function_source", { entry: "override.mjs", flags: ["--renames=on"] });
  assert.equal((await importOutput()).text, "override");
  assert.equal((await importOutput("main/reader.mjs")).fetchValue(), 7);
});

test("a returned call reading a factory closure's source stops before publication", () => {
  const { verdict } = runSpec("admission_factory_source", { flags: ["--renames=on"], expected: 1 });
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "unimplemented host function %Function.prototype.toString%");
});

test("a returned call keeps the closure receiver and its capture after the factory moves", async () => {
  const { importOutput } = runSpec("admission_factory_source", { entry: "override.mjs", flags: ["--renames=on"] });
  assert.equal((await importOutput()).result, 7);
  const { makeReader } = await importOutput("main/factory.mjs");
  assert.equal(makeReader(9)(), 9);
});
