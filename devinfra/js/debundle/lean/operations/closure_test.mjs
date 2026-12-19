import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { parseModule } from "../native_js/parse_module.mjs";
import { movedLeaf, movedReadingEntry, certify, previewAfterRefusal, stageMove, strictRefusal } from "./check_move.mjs";

const pairLeaf = { target: "pair.mjs", importOrder: [], imports: { "entry.mjs": ["pair.mjs"] } };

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
  const root = path.join(import.meta.dirname, "fixtures", fixture);
  const source = path.join(root, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, fixture + "-")), "out");
  const operations = path.join(root, "operations.json");
  certify(source, operations, out);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(namedImports(entry), [["./multiply.mjs", ["mul"]]]);
  assert.deepEqual(namedImports(path.join(out, "multiply.mjs")), [["./base.mjs", ["scale"]]]);
  assert.equal(invokeExport(source), expectedOutput);
  assert.equal(invokeExport(entry), expectedOutput);
}

test("a forwarded closure reads the live marker after the exact swap", async () => {
  const source = (body) =>
    `function pass(fn) { ${body} } export const marker = 42; export const reader = pass(() => marker);`;
  const move = (body) => {
    const { entry, operation, out } = stageMove(source(body), [0, 2]);
    writeFileSync(
      operation,
      JSON.stringify([{ source: "entry.mjs", target: "moved.mjs", units: [0, 2], importOrder: ["entry.mjs"] }])
    );
    return { entry, operation, out };
  };
  const { entry, operation, out } = move("return fn;");
  certify(entry, operation, out);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(api.reader(), api.marker);
    assert.equal(api.marker, 42);
  }
  const eager = move("return fn();");
  assert.equal((await import(pathToFileURL(eager.entry))).reader, 42);
  strictRefusal([eager.entry, eager.operation, eager.out]);
});

test("move a const arrow and call it after module evaluation", () => {
  compareClosures("arrow_closure", '["mul",30]\n');
});

test("a moved factory keeps distinct source text on closures with equal lowered bodies", async () => {
  const sources = ["function(){/*left*/return 1}", "function(){/*right*/return 1}"];
  const { entry, operation, out } = stageMove(
    `export {}; function factory(){return [${sources.join(", ")}]} export const result = factory();`,
    [1],
    pairLeaf
  );
  const verdict = certify(entry, operation, out);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "pair.mjs"]);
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
  const root = path.join(import.meta.dirname, "fixtures", "reentrant_loader");
  const source = path.join(root, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "loader");
  const verdict = certify(source, path.join(root, "operations.json"), out);
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "loader.mjs"]);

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
  const root = path.join(import.meta.dirname, "fixtures", "deferred_capture");
  const source = path.join(root, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "deferred-capture-")), "out");
  certify(source, path.join(root, "operations.json"), out);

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
  const provider = path.join(copy, "value.mjs");
  const text = readFileSync(provider, "utf8");
  writeFileSync(provider, text.replace("value = 6", "value = 9"));
  assert.deepEqual(observeModule(path.join(copy, "consumer.mjs")), {
    output: "true reader 9 9 () => value\n",
    exports: {},
  });
});

const crossedCapture = path.join(import.meta.dirname, "fixtures", "crossed_capture");

test("advance a var initializer past a deferred reader and independent startup effects", () => {
  const source = path.join(crossedCapture, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "crossed-capture-")), "out");
  previewAfterRefusal([source, path.join(crossedCapture, "operations.json"), out], {
    stop: "console",
    level: "up-to-stop",
  });
  assert.deepEqual(namedImports(path.join(out, "entry.mjs")), [["./helper.mjs", ["helper"]]]);
  assert.match(readFileSync(path.join(out, "helper.mjs"), "utf8"), /var helper/);

  const consumer = path.join(crossedCapture, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, { output: "before\nbetween\n10 3 helper observer\n", exports: {} });
  assert.deepEqual(observeModule(emittedConsumer), original);
});

for (const interaction of ["observer(4);", "register(observer);"]) {
  test(`refuse to advance the captured var across ${interaction}`, () => {
    const source = readFileSync(path.join(crossedCapture, "entry.mjs"), "utf8");
    rejectMove(source.replace('console.log("between");', interaction), [4], /moved region/, movedLeaf);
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

test("advance a var initializer past a deferred reader and its immediate alias", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "crossed-alias-"));
  const source = path.join(root, "entry.mjs");
  const operations = path.join(root, "operation.json");
  const out = path.join(root, "out");
  writeFileSync(source, crossedAliasProgram('console.log("between");'));
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "helper.mjs",
        units: [4],
        importOrder: [],
        imports: { "entry.mjs": ["helper.mjs"] },
      },
    ])
  );

  previewAfterRefusal([source, operations, out], { stop: "console", level: "up-to-stop" });
  const original = observeModule(source);
  assert.equal(original.output, "before\nbetween\ntrue 10\n");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

for (const interaction of ["alias(4);", "register(alias);"]) {
  test(`refuse to advance the captured var across ${interaction}`, () => {
    rejectMove(crossedAliasProgram(interaction), [4], /moved region/, movedLeaf);
  });
}

test("move a function declaration whose first call precedes it in the source", async () => {
  compareClosures("hoisted_function", '["mul",30]\n');
  const { startup } = await import(path.join(import.meta.dirname, "fixtures", "hoisted_function", "entry.mjs"));
  assert.equal(startup, 42);
});

test("retain a function with a deferred body and link its moved capture", () => {
  const root = path.join(import.meta.dirname, "fixtures", "retained_function");
  const source = path.join(root, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "retained-function-")), "out");
  const verdict = certify(source, path.join(root, "operations.json"), out);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "step.mjs"]);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(namedImports(entry), [["./step.mjs", ["step"]]]);

  const consumer = path.join(root, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, { output: "0 3 3\n9 9\n", exports: {} });
  assert.deepEqual(observeModule(emittedConsumer), original);
});

function rejectMove(input, units, reason, layout) {
  const { entry, operation, out } = stageMove(input, units, layout);
  assert.match(strictRefusal([entry, operation, out]).reason, reason);
}

test("refuse to split a mutable function binding from a closure that writes it", () => {
  const input = "function next() { return 1; } const reset = () => { next = () => 2; }; export const result = reset;";
  for (const units of [[0], [1]]) {
    rejectMove(input, units, /assignment to imported binding next/, movedLeaf);
  }
});

test("refuse to move a function away from a retained constant it reads", () => {
  for (const input of [
    "const scale = 3; function total(x) { return x * scale; } export { total };",
    "const scale = 3; const total = (x) => x * scale; export { total };",
  ]) {
    rejectMove(input, [1], /entry exports do not resolve to the same live cells/, movedReadingEntry);
  }
});

test("refuse a closure that can observe its original module URL", () => {
  rejectMove(
    "const url = () => import.meta.url; export const result = url;",
    [0],
    /unit 0 uses import\(\) or import\.meta and must stay/,
    movedLeaf
  );
});

test("keep arrow initialization ordered for an earlier reader even when the source also contains a hoist", () => {
  rejectMove(
    "const scale = 6; console.log(scale, typeof mul); function foo() { return scale; } const mul = () => foo(); export const result = mul;",
    [0, 2, 3],
    /changes executable source order/,
    movedLeaf
  );
});

test("refuse to move an initializer ahead of a crossed callback invocation", () => {
  rejectMove(
    "const reader = () => value; const result = reader(); const value = 6; export { reader, result, value };",
    [2],
    /moved region|may not complete ahead|TDZ/,
    movedLeaf
  );
});

test("refuse to move an initializer ahead of handing its deferred closure to a host", () => {
  rejectMove(
    "const reader = () => value; opaqueHost(reader); const value = 6; export { reader, value };",
    [2],
    /moved region|may not complete ahead|TDZ/,
    movedLeaf
  );
});

test("refuse to separate a deferred function from a binding it writes", () => {
  const input = readFileSync(path.join(import.meta.dirname, "fixtures", "retained_function", "entry.mjs"), "utf8");
  rejectMove(input, [0, 1], /assignment to imported binding count/, movedLeaf);
});

test("move a function with a deferred body together with the binding it writes", () => {
  const root = path.join(import.meta.dirname, "fixtures", "retained_function");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "deferred-function-")), "out");
  const operations = path.join(path.dirname(out), "operations.json");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "moved.mjs",
        units: [0, 1, 2],
        importOrder: [],
        imports: { "entry.mjs": ["moved.mjs"] },
      },
    ])
  );
  certify(path.join(root, "entry.mjs"), operations, out);
  assert.deepEqual(namedImports(path.join(out, "entry.mjs")), [["./moved.mjs", ["collect", "count"]]]);
  copyFileSync(path.join(root, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), observeModule(path.join(root, "consumer.mjs")));
});

test("refuse a retained function that uses direct eval", () => {
  rejectMove(
    "const step = 3; function collect(options) { for (var key in options) eval('step'); } export { collect };",
    [0],
    /direct `eval`/,
    movedLeaf
  );
});
