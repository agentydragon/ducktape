import assert from "node:assert/strict";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { hostFlags, runDebundle } from "../../check_move.mjs";
import { observeModule } from "../../../testing/observe_module.mjs";

// Certified startup by default. `typeof Inner` is the only ambient read, so
// promising it lets the reference run reach the end of the module.
function split(source, units, flags = []) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-definition-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target: "worker.mjs", units, importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } },
    ])
  );
  const args = [...flags, ...hostFlags({ globals: { Inner: "absent" } }), entry, ops, out];
  const run = runDebundle(args);
  return { entry, out, run };
}

function assertCertified(run) {
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

// Units 0-3: `log`, `note`, `Base`, `pick`. `note` and `pick` log when called.
const prologue =
  "const log = []; function note(v) { log.push(v); return v; } " +
  'class Base { m() { return "base"; } static s() { return "s"; } } ' +
  'function pick() { note("heritage"); return Base; }';

// `SELF` is the name the class body sees: the declared name, or a class expression's own name.
const shapes = [
  { name: "plain class", heritage: "", body: '{ m() { return note("m"); } }' },
  {
    name: "self-referencing class",
    heritage: "",
    body: "{ static make() { return new SELF(); } }",
  },
  {
    name: "subclass using super",
    heritage: "extends Base",
    body: '{ m() { return super.m() + "!"; } static t() { return super.s() + SELF.name; } }',
  },
  {
    name: "class with static fields and a static block",
    readsSelfDuringDefinition: true,
    heritage: "",
    body: '{ static f = note("field"); static { note("block"); this.g = SELF.f; } }',
  },
  { name: "subclass of a heritage call", heritage: "extends pick()", body: "{}" },
  { name: "class with a computed key", heritage: "", body: '{ [note("key")]() { return 1; } }' },
];

// `X` is the module binding; a named class expression's own name `Inner` is visible only in its body.
const forms = [
  { name: "class declaration", define: (h, b) => `class X ${h} ${b.replaceAll("SELF", "X")}` },
  {
    name: "anonymous `const` class expression",
    outerSelf: true,
    define: (h, b) => `const X = class ${h} ${b.replaceAll("SELF", "X")};`,
  },
  {
    name: "named `let` class expression",
    define: (h, b) => `let X = class Inner ${h} ${b.replaceAll("SELF", "Inner")};`,
  },
  {
    name: "anonymous `var` class expression",
    outerSelf: true,
    define: (h, b) => `var X = class ${h} ${b.replaceAll("SELF", "X")};`,
  },
];

// Observe through an export so that certified startup can run the whole module.
const observe =
  "const seen = [log.join(), X.name, typeof Inner, new X() instanceof Base, X.make?.() instanceof X, X.t?.(), X.g]; " +
  'const x = new X(); seen.push(typeof x.m === "function" ? x.m() : x.key?.()); export { X, seen };';

for (const form of forms) {
  for (const shape of shapes) {
    const definition = form.define(shape.heritage, shape.body);

    // The static block reads the outer binding while it is still uninitialized
    // (`const`) or undefined (`var`), so both programs throw and startup cannot
    // be certified. The other definitions finish and certify all outcomes.
    const throws = Boolean(shape.readsSelfDuringDefinition && form.outerSelf);
    test(`move a ${shape.name} as a ${form.name} with the units it reads`, () => {
      const source = `${prologue} ${definition} ${observe}`;
      const { entry, out, run } = split(source, [0, 1, 2, 3, 4], throws ? ["--placement-only"] : []);
      if (throws) {
        assert.equal(run.status, 0, run.stdout + run.stderr);
        assert.equal(JSON.parse(run.stdout).reference.end, "stopped");
      } else {
        assert.deepEqual(assertCertified(run).modules.toSorted(), ["entry.mjs", "worker.mjs"]);
      }
      const original = observeModule(entry);
      assert.equal("error" in original, throws);
      assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
    });

    // The checker has no summary for `log.push`, so nothing may pass it.
    test(`refuse moving a ${shape.name} as a ${form.name} ahead of an effect`, () => {
      const source = `${prologue} log.push("effect"); ${definition} ${observe}`;
      const { out, run } = split(source, [0, 1, 2, 3, 5]);
      assert.equal(run.status, 1, run.stdout + run.stderr);
      assert.ok(JSON.parse(run.stdout).refusal.scheduleFailure, JSON.parse(run.stdout).reason);
      assert.equal(existsSync(out), false);
    });
  }
}

for (const heritage of ["", "extends Base"]) {
  test(`class Inner ${heritage} binds its name before static fields and blocks`, () => {
    const move = (read) =>
      split(
        `let seen = 0;
         class Base {}
         const before = ${read};
         const X = class Inner ${heritage} {
           static self = Inner;
           static { seen = this.self === this ? 1 : 2; }
         };
         export { before, seen };`,
        [0, 1, 3]
      );
    const { entry, out, run } = move("0");
    assertCertified(run);
    const expected = { output: "", exports: { before: 0, seen: 1 } };
    assert.deepEqual(observeModule(entry), expected);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);

    const conflict = move("seen");
    assert.equal(conflict.run.status, 1, conflict.run.stdout + conflict.run.stderr);
    assert.ok(JSON.parse(conflict.run.stdout).refusal.scheduleFailure);
    assert.equal(existsSync(conflict.out), false);
  });
}

test("a `const` class whose static initializer reads its own binding throws in both programs", () => {
  const source = "const X = class { static f = X; }; export { X };";
  // A startup that throws cannot be certified; the preview still keeps the throw.
  const { entry, out, run } = split(source, [0], ["--placement-only"]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", error: "ReferenceError" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});
