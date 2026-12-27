import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, cpSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

function stage(source, members, imports = []) {
  return stageSelectorSpec(source, [{ id: "moved", members, imports }]);
}

function namedImports(file) {
  return parseModule(file)
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((specifier) => specifier.local.name)]);
}

function invokeExport(file) {
  const run = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      "const { result } = await import(process.argv[1]); console.log(JSON.stringify([result.name, result(5)]));",
      pathToFileURL(file).href,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return run.stdout;
}

function compareClosures(fixture, expectedOutput) {
  const root = path.join(import.meta.dirname, "../../fixtures", fixture);
  const source = path.join(root, "entry.mjs");
  const staged = stageExistingSelectorSpec(
    source,
    [
      { id: "base", members: ["scale"] },
      { id: "multiply", members: ["mul"], imports: ["base"] },
    ],
    { chunkImports: ["multiply"] }
  );
  const { out } = staged;
  certifyStartup(staged.args);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(namedImports(entry), [["./main/multiply.mjs", ["mul"]]]);
  assert.deepEqual(namedImports(path.join(out, "main", "multiply.mjs")), [["./base.mjs", ["scale"]]]);
  assert.equal(invokeExport(source), expectedOutput);
  assert.equal(invokeExport(entry), expectedOutput);
}

test("a forwarded closure reads the live marker after the exact swap", async () => {
  const source = (body) =>
    `function pass(fn) { ${body} } export const marker = 42; export const reader = pass(() => marker);`;
  const move = (body) => stage(source(body), ["pass", "reader"], ["main"]);
  const accepted = move("return fn;");
  const { entry, out } = accepted;
  certifyStartup(accepted.args);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(api.reader(), api.marker);
    assert.equal(api.marker, 42);
  }
  const eager = move("return fn();");
  assert.equal((await import(pathToFileURL(eager.entry))).reader, 42);
  strictRefusal(eager.args);
});

test("move a const arrow and call it after module evaluation", () => {
  compareClosures("arrow_closure", '["mul",30]\n');
});

test("a moved factory keeps distinct source text on closures with equal lowered bodies", async () => {
  const sources = ["function(){/*left*/return 1}", "function(){/*right*/return 1}"];
  const staged = stageSelectorSpec(
    `export {}; function factory(){return [${sources.join(", ")}]} export const result = factory();`,
    [{ id: "pair", members: ["factory"] }]
  );
  const { entry, out } = staged;
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/pair.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { result } = await import(pathToFileURL(file));
    assert.notEqual(result[0], result[1]);
    assert.deepEqual(
      result.map((fn) => fn()),
      [1, 1]
    );
    assert.deepEqual(
      result.map((fn) => Function.prototype.toString.call(fn)),
      sources
    );
  }
});

test("a moved loader exposes partial exports during reentry and retries after a throw", async () => {
  const root = path.join(import.meta.dirname, "../../fixtures", "reentrant_loader");
  const source = path.join(root, "entry.mjs");
  const staged = stageExistingSelectorSpec(source, [{ id: "loader", members: ["select", "replace", "loader"] }]);
  const { out } = staged;
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/loader.mjs"]);

  for (const file of [source, path.join(out, "entry.mjs")]) {
    const { loader, replace } = await import(pathToFileURL(file));
    const failure = new Error("initialization failed");
    const attempts = [];
    const load = loader({
      init(exports, module) {
        assert.equal(this, undefined);
        attempts.push(exports);
        assert.equal(load(), exports);
        if (attempts.length === 1) throw failure;
        module.exports = { completed: exports };
      },
    });
    assert.equal(attempts.length, 0);
    assert.throws(load, (error) => error === failure);
    const result = load();
    assert.equal(attempts.length, 2);
    assert.notEqual(attempts[0], attempts[1]);
    assert.equal(result.completed, attempts[1]);

    // Only a cold loader should consult the replacement selector.
    const cold = loader({});
    replace(() => {
      throw failure;
    });
    assert.equal(load(), result);
    assert.throws(cold, (error) => error === failure);
  }
});

test("move an initializer across a deferred closure only when it runs after initialization", () => {
  const root = path.join(import.meta.dirname, "../../fixtures", "deferred_capture");
  const source = path.join(root, "entry.mjs");
  const staged = stageExistingSelectorSpec(source, [{ id: "value", members: ["value"] }]);
  const { out } = staged;
  certifyStartup(staged.args);

  const consumer = path.join(root, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(consumer), {
    output: "true reader 6 6 () => value\n",
    exports: {},
  });
  assert.deepEqual(observeModule(emittedConsumer), observeModule(consumer));

  // Keep the same reader, alias and consumer. Change only its imported cell.
  const copy = path.join(path.dirname(out), "changed");
  cpSync(out, copy, { recursive: true });
  const provider = path.join(copy, "main", "value.mjs");
  const text = readFileSync(provider, "utf8");
  writeFileSync(provider, text.replace("value = 6", "value = 9"));
  assert.deepEqual(observeModule(path.join(copy, "consumer.mjs")), {
    output: "true reader 9 9 () => value\n",
    exports: {},
  });
});

const crossedCapture = path.join(import.meta.dirname, "../../fixtures", "crossed_capture");

for (const interaction of ["observer(4);", "register(observer);"]) {
  test(`refuse to advance the captured var across ${interaction}`, () => {
    const source = readFileSync(path.join(crossedCapture, "entry.mjs"), "utf8");
    rejectMove(source.replace('console.log("between");', interaction), ["helper"], /may move past statement 0/);
  });
}

function crossedAliasProgram(interaction) {
  return `console.log("before");
var observer = n => helper(n);
var alias = observer;
${interaction}
var helper = n => n * 2;
console.log(alias === observer, alias(5));
export { alias, helper };`;
}

for (const interaction of ["alias(4);", "register(alias);"]) {
  test(`refuse to advance the captured var across ${interaction}`, () => {
    rejectMove(crossedAliasProgram(interaction), ["helper"], /may move past statement 0/);
  });
}

test("move a function declaration whose first call precedes it in the source", async () => {
  compareClosures("hoisted_function", '["mul",30]\n');
  const { startup } = await import(path.join(import.meta.dirname, "../../fixtures", "hoisted_function", "entry.mjs"));
  assert.equal(startup, 42);
});

test("retain a function with a deferred body and link its moved capture", () => {
  const root = path.join(import.meta.dirname, "../../fixtures", "retained_function");
  const source = path.join(root, "entry.mjs");
  const staged = stageExistingSelectorSpec(source, [{ id: "step", members: ["step"] }]);
  const { out } = staged;
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/step.mjs"]);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(namedImports(entry), [["./main/step.mjs", ["step"]]]);

  const consumer = path.join(root, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, { output: "0 3 3\n9 9\n", exports: {} });
  assert.deepEqual(observeModule(emittedConsumer), original);
});

function rejectMove(input, members, reason, imports = []) {
  assert.match(strictRefusal(stage(input, members, imports).args).reason, reason);
}

test("refuse to split a mutable function binding from a closure that writes it", () => {
  const input = "function next() { return 1; } const reset = () => { next = () => 2; }; export const result = reset;";
  for (const [member, imports] of [
    ["next", []],
    ["reset", ["main"]],
  ]) {
    rejectMove(input, [member], /assignment to imported binding next/, imports);
  }
});

test("refuse to move a function away from a retained constant it reads", () => {
  for (const input of [
    "const scale = 3; function total(x) { return x * scale; } export { total };",
    "const scale = 3; const total = (x) => x * scale; export { total };",
  ]) {
    rejectMove(input, ["total"], /entry exports resolve to different linked cells/, ["main"]);
  }
});

test("refuse a closure that can observe its original module URL", () => {
  rejectMove(
    "const url = () => import.meta.url; export const result = url;",
    ["url"],
    /unit 0 uses import\(\) or import\.meta and must stay/
  );
});

for (const kind of ["function*", "async function*"]) {
  const source = `const step = 2; ${kind} steps() { yield import.meta.host?.("step") ?? step; } export { step, steps };`;

  test(`move a constant away from an \`${kind}\` that reads a host member of \`import.meta\``, () => {
    const staged = stage(source, ["step"]);
    const { entry, out } = staged;
    certifyStartup(staged.args);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      const consumer = path.join(path.dirname(file), "consumer.mjs");
      writeFileSync(
        consumer,
        `import { steps } from "./entry.mjs"; const made = steps();
         console.log(Object.prototype.toString.call(made), steps.length, (await made.next()).value);`
      );
      const tag = kind === "function*" ? "Generator" : "AsyncGenerator";
      assert.deepEqual(observeModule(consumer), { output: `[object ${tag}] 0 2\n`, exports: {} });
    }
  });

  test(`refuse to move an \`${kind}\` that reads a host member of \`import.meta\``, () => {
    rejectMove(source, ["steps"], /unit 1 uses import\(\) or import\.meta and must stay/);
  });
}

test("keep arrow initialization ordered for an earlier reader even when the source also contains a hoist", () => {
  rejectMove(
    "const scale = 6; console.log(scale, typeof mul); function foo() { return scale; } const mul = () => foo(); export const result = mul;",
    ["scale", "foo", "mul"],
    /may move past statement 1/
  );
});

test("refuse to move an initializer ahead of a crossed callback invocation", () => {
  rejectMove(
    "const reader = () => value; const result = reader(); const value = 6; export { reader, result, value };",
    ["value"],
    /gives `result` a different content|may move past statement 1/
  );
});

test("refuse to move an initializer ahead of handing its deferred closure to a host", () => {
  rejectMove(
    "const reader = () => value; opaqueHost(reader); const value = 6; export { reader, value };",
    ["value"],
    /gives `result` a different content|may move past statement 1/
  );
});

test("refuse to separate a deferred function from a binding it writes", () => {
  const input = readFileSync(
    path.join(import.meta.dirname, "../../fixtures", "retained_function", "entry.mjs"),
    "utf8"
  );
  rejectMove(input, ["step", "count"], /assignment to imported binding count/);
});

test("move a function with a deferred body together with the binding it writes", () => {
  const root = path.join(import.meta.dirname, "../../fixtures", "retained_function");
  const staged = stageExistingSelectorSpec(path.join(root, "entry.mjs"), [
    { id: "moved", members: ["step", "count", "collect"] },
  ]);
  const { out } = staged;
  certifyStartup(staged.args);
  assert.deepEqual(namedImports(path.join(out, "entry.mjs")), [["./main/moved.mjs", ["collect", "count"]]]);
  copyFileSync(path.join(root, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), observeModule(path.join(root, "consumer.mjs")));
});

test("refuse a retained function that uses direct eval", () => {
  rejectMove(
    "const step = 3; function collect(options) { for (var key in options) eval('step'); } export { collect };",
    ["step"],
    /direct `eval`/
  );
});
