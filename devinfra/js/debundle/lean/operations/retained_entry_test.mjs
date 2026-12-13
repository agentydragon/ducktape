import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { parseModule } from "../native_js/parse_module.mjs";
import { certify } from "./exchange_checks.mjs";

function move(name, expectedExit, input = "entry.mjs") {
  const fixture = path.join(import.meta.dirname, "fixtures", name);
  const source = path.join(fixture, input);
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, name + "-")), "out");
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", source, path.join(fixture, "operation.json"), out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return { source, out, verdict: JSON.parse(run.stdout) };
}

test("extract constants while the entry still prints count once and exports its value", () => {
  const { source, out, verdict } = move("retained_log", 0);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => s.source.value),
    ["./worker.mjs"]
  );
  assert.deepEqual(imports[0].specifiers.map((s) => s.local.name).toSorted(), ["count", "peer"]);
  const original = observeModule(source);
  assert.deepEqual(original, { output: "count 7\n", exports: { result: 7 } });
  assert.deepEqual(observeModule(entry), original);
});

test("preserve the host lookup, method receiver and arguments when log throws", () => {
  const { source, out } = move("retained_log", 0);
  const host = path.join(path.dirname(source), "throwing_console.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: 'read console\nread log\n{"sameReceiver":true,"args":["count",7]}\n',
    error: "RangeError",
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move a throwing initializer ahead of the retained log", () => {
  const { source, out, verdict } = move("hoisted_throw", 1);
  assert.deepEqual(observeModule(source), { output: "before initializer 7\n", error: "ReferenceError" });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /operation 1: .*source order/i);
  assert.equal(existsSync(out), false);
});

function checkAmbientCall(preloads, expected) {
  const { source, out } = move("ambient_call", 0);
  const host = preloads.map((name) => path.join(path.dirname(source), name));
  assert.deepEqual(observeModule(source, ...host), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), ...host), expected);
}

test("resolve arbitrary host names in receiver, property and argument order", () => {
  checkAmbientCall(["receiver.mjs", "argument.mjs"], {
    output: 'read foo\nread bar\nread xyzzy\n{"sameReceiver":true,"args":[1234,42]}\n',
    exports: { result: 7 },
  });
});

test("a missing receiver throws before reading the argument", () => {
  checkAmbientCall(["argument.mjs"], { output: "", error: "ReferenceError" });
});

test("a missing argument throws after the method lookup and before the call", () => {
  checkAmbientCall(["receiver.mjs"], { output: "read foo\nread bar\n", error: "ReferenceError" });
});

test("extract n while preserving the computed key, method getter, receiver, and arguments", () => {
  const { source, out, verdict } = move("computed_call", 0);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => s.source.value),
    ["./worker.mjs"]
  );
  assert.deepEqual(
    imports[0].specifiers.map((s) => s.local.name),
    ["n"]
  );
  assert.deepEqual(observeModule(path.join(out, "worker.mjs")), { output: "", exports: { n: 7 } });

  const host = path.join(path.dirname(source), "host.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: 'read foo\ncall key\nread method\n{"sameReceiver":true,"args":[7]}\n',
    exports: { result: 7 },
  });
  assert.deepEqual(observeModule(entry, host), original);
});

test("a throwing computed key prevents the method getter and the call", () => {
  const { source, out } = move("computed_call", 0);
  const host = path.join(path.dirname(source), "throwing_key.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, { output: "read foo\ncall key\n", error: "RangeError" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move n when the retained expression writes to it", () => {
  const { source, out, verdict } = move("computed_call", 1, "write.mjs");
  const host = path.join(path.dirname(source), "host.mjs");
  assert.deepEqual(observeModule(source, host), { output: "read foo\ncall key\nread method\n", error: "TypeError" });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /assignment to imported binding n/);
  assert.equal(existsSync(out), false);
});

test("annotated AST mode distinguishes captured writes from shadowed writes inside closures", () => {
  const fixture = path.join(import.meta.dirname, "fixtures", "computed_call");
  const operations = path.join(fixture, "operation.json");
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "writes-"));
  for (const [param, status] of [
    ["", "rejected"],
    ["n", "accepted"],
  ]) {
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, `const n = 7; foo(n, (${param}) => n++); export const result = n;\n`);
    const program = parseModule(source);
    const closure = program.body[1].expression.arguments[1];
    const write = closure.body.argument;
    assert.equal(write.name, "n");
    assert.deepEqual(closure.opaqueCaptures, param ? [] : ["n"]);
    if (param) {
      assert.equal(write.k, "L");
      assert.ok(Number.isInteger(write.b));
      assert.equal(write.b, closure.params[0].b);
    } else {
      assert.equal(write.k, "T");
    }
    const ast = path.join(dir, "entry.json");
    writeFileSync(ast, JSON.stringify(program));
    const run = spawnSync(process.env.OPERATIONS, ["--placement-only", ast, operations], { encoding: "utf8" });
    assert.ifError(run.error);
    const verdict = JSON.parse(run.stdout);
    assert.equal(verdict.status, status, run.stdout);
    assert.equal(run.status, status === "accepted" ? 0 : 1, run.stderr);
    if (status === "rejected") assert.match(verdict.reason, /assignment to imported binding n/);
  }
});

test("retain if, block, and try statements while extracting a binding they capture", () => {
  const { source, out, verdict } = move("retained_control", 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
  assert.deepEqual(observeModule(path.join(out, "worker.mjs")), { output: "", exports: { tag: 7 } });

  const host = path.join(path.dirname(source), "host.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: "register\nblock 2\nraise\ncatch 5\nfinally 7\ncallback 7\n",
    exports: { result: 7 },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse a deferred write to a moved binding inside a retained try", () => {
  const { source, out, verdict } = move("retained_control", 1, "write.mjs");
  const host = path.join(path.dirname(source), "host.mjs");
  assert.deepEqual(observeModule(source, host), { output: "register\n7\n", exports: { result: 7 } });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /operation 1: .*assignment to imported binding tag/);
  assert.equal(existsSync(out), false);
});

test("a retained class cannot use direct eval to find an extracted name", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-eval-"));
  const source = path.join(tmp, "entry.mjs");
  const operations = path.join(import.meta.dirname, "fixtures", "computed_call", "operation.json");
  const out = path.join(tmp, "out");
  writeFileSync(source, 'const n = 7; class Reader { read() { return eval("n"); } } export { Reader };');
  const run = spawnSync(process.env.OPERATIONS, [source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout);
  assert.match(JSON.parse(run.stdout).reason, /direct .*eval/);
  assert.equal(existsSync(out), false);
});

test("keep evaluating a provider in entry order after moving its last entry reference", () => {
  const fixture = path.join(import.meta.dirname, "fixtures", "retained_entry_import");
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "ordered");
  certify(source, path.join(fixture, "operation.json"), out);
  const entry = path.join(out, "entry.mjs");
  const { body, sourceText } = parseModule(entry);
  const imports = body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => [s.source.value, s.specifiers.map((spec) => spec.local.name)]),
    [
      ["./log.mjs", ["log"]],
      ["./first.mjs", []],
      ["./second.mjs", ["second"]],
      ["./use-first.mjs", ["useFirst"]],
    ]
  );
  const original = observeModule(source);
  assert.deepEqual(original, { output: "", exports: { default: [1, 2, "first,second"] } });
  assert.deepEqual(observeModule(entry), original);

  // The first provider is still reachable through use-first, but now runs second.
  const copy = path.join(process.env.TEST_TMPDIR, "missing-request");
  cpSync(out, copy, { recursive: true });
  const changed = path.join(copy, "entry.mjs");
  const bare = imports[1];
  writeFileSync(changed, sourceText.slice(0, bare.start) + sourceText.slice(bare.end));
  assert.deepEqual(observeModule(changed), { output: "", exports: { default: [2, 1, "second,first"] } });
});
