import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { certify, previewAfterRefusal, strictRefusal } from "../../check_move.mjs";

function paths(name, input) {
  const fixture = path.join(import.meta.dirname, "../../fixtures", name);
  const source = path.join(fixture, input);
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, name + "-")), "out");
  return { source, operations: path.join(fixture, "operation.json"), out };
}

function previewHost(name, stop) {
  const { source, operations, out } = paths(name, "entry.mjs");
  const verdict = previewAfterRefusal([source, operations, out], { level: "all-outcomes", stop });
  return { source, out, verdict };
}

function refuse(name, input) {
  const { source, operations, out } = paths(name, input);
  const verdict = strictRefusal([source, operations, out]);
  assert.equal(verdict.refusal.operation, 1);
  return { source, verdict };
}

test("extract constants while the entry still prints count once and exports its value", () => {
  const { source, out, verdict } = previewHost("retained_log", "console");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => s.source.value),
    ["./values.mjs"]
  );
  assert.deepEqual(imports[0].specifiers.map((s) => s.local.name).toSorted(), ["count", "peer"]);
  const original = observeModule(source);
  assert.deepEqual(original, { output: "count 7\n", exports: { result: 7 } });
  assert.deepEqual(observeModule(entry), original);
});

test("preserve the host lookup, method receiver and arguments when log throws", () => {
  const { source, out } = previewHost("retained_log", "console");
  const host = path.join(path.dirname(source), "throwing_console.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: 'read console\nread log\n{"sameReceiver":true,"args":["count",7]}\n',
    error: "RangeError",
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move a throwing initializer ahead of the retained log", () => {
  const { source, verdict } = refuse("hoisted_throw", "entry.mjs");
  assert.deepEqual(observeModule(source), { output: "before initializer 7\n", error: "ReferenceError" });
  assert.match(verdict.refusal.reason, /cannot exchange units 1 and 2; unit 2 may not complete ahead/);
});

function checkAmbientCall(preloads, expected) {
  const { source, out } = previewHost("ambient_call", "foo");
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
  const { source, out, verdict } = previewHost("computed_call", "foo");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "number.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => s.source.value),
    ["./number.mjs"]
  );
  assert.deepEqual(
    imports[0].specifiers.map((s) => s.local.name),
    ["n"]
  );
  assert.deepEqual(observeModule(path.join(out, "number.mjs")), { output: "", exports: { n: 7 } });

  const host = path.join(path.dirname(source), "host.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: 'read foo\ncall key\nread method\n{"sameReceiver":true,"args":[7]}\n',
    exports: { result: 7 },
  });
  assert.deepEqual(observeModule(entry, host), original);
});

test("a throwing computed key prevents the method getter and the call", () => {
  const { source, out } = previewHost("computed_call", "foo");
  const host = path.join(path.dirname(source), "throwing_key.mjs");
  const original = observeModule(source, host);
  assert.deepEqual(original, { output: "read foo\ncall key\n", error: "RangeError" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move n when the retained expression writes to it", () => {
  const { source, verdict } = refuse("computed_call", "write.mjs");
  const host = path.join(path.dirname(source), "host.mjs");
  assert.deepEqual(observeModule(source, host), { output: "read foo\ncall key\nread method\n", error: "TypeError" });
  assert.equal(verdict.refusal.reason, "move 1: unit 1 would introduce an assignment to imported binding n");
});

test("annotated AST mode distinguishes captured writes from shadowed writes inside closures", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "writes-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "counter.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["counter.mjs"] },
      },
    ])
  );
  for (const [param, status] of [
    ["", "rejected"],
    ["n", "accepted"],
  ]) {
    const source = path.join(dir, "entry.mjs");
    writeFileSync(
      source,
      `const n = 7; invoke(n, (${param}) => n++); function invoke(value, update) { return update(value); } export const result = n;\n`
    );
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
    const run = spawnSync(process.env.OPERATIONS, [ast, operations], { encoding: "utf8" });
    assert.ifError(run.error);
    const verdict = JSON.parse(run.stdout);
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.status, status, run.stdout);
    assert.equal(run.status, status === "accepted" ? 0 : 1, run.stderr);
    if (status === "accepted") {
      assert.equal(verdict.scope, "ast");
      assert.equal(verdict.agreement, "reference-checkpoint");
    }
    // AST mode only checks. Run the same move on source to exercise emission.
    const out = path.join(dir, status);
    const original = observeModule(source);
    if (status === "rejected") {
      const refused = strictRefusal([source, operations, out]);
      assert.equal(refused.refusal.operation, 1);
      assert.equal(refused.refusal.reason, "move 1: unit 1 would introduce an assignment to imported binding n");
      assert.deepEqual(verdict.refusal, refused.refusal);
      assert.equal(verdict.certificateStartup, undefined);
      assert.deepEqual(original, { output: "", error: "TypeError" });
    } else {
      const emitted = certify(source, operations, out);
      assert.equal(verdict.guarantee, "all-outcomes");
      assert.deepEqual(verdict.guarantees, emitted.guarantees);
      assert.equal(verdict.reference.end, "normal");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
      assert.deepEqual(original, { output: "", exports: { result: 7 } });
      assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
    }
  }
});

test("retain if, block, and try statements while extracting a binding they capture", () => {
  const { source, operations, out } = paths("retained_control", "entry.mjs");
  const verdict = certify(source, operations, out);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "tag.mjs"]);
  assert.deepEqual(observeModule(path.join(out, "tag.mjs")), { output: "", exports: { tag: 7 } });
  const original = observeModule(source);
  assert.deepEqual(original, {
    output: "",
    exports: { result: 7, trace: ["register", "block", 2, "raise", "catch", 5, "finally", 7, "callback", 7] },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("refuse a deferred write to a moved binding inside a retained try", () => {
  const { source, verdict } = refuse("retained_control", "write.mjs");
  const host = path.join(path.dirname(source), "host.mjs");
  assert.deepEqual(observeModule(source, host), { output: "register\n7\n", exports: { result: 7 } });
  assert.equal(verdict.refusal.reason, "move 1: unit 1 would introduce an assignment to imported binding tag");
});

test("a retained class cannot use direct eval to find an extracted name", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-eval-"));
  const source = path.join(tmp, "entry.mjs");
  const operations = path.join(import.meta.dirname, "../../fixtures", "computed_call", "operation.json");
  const out = path.join(tmp, "out");
  writeFileSync(source, 'const n = 7; class Reader { read() { return eval("n"); } } export { Reader };');
  const verdict = strictRefusal([source, operations, out]);
  assert.equal(verdict.refusal, undefined);
  assert.match(verdict.reason, /scope resolution does not support direct `eval`/);
});

test("keep evaluating a provider in entry order after moving its last entry reference", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "retained_entry_import");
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
