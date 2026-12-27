import assert from "node:assert/strict";
import { copyFileSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { placement, certifyStartup, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "super_members");

function splitAndObserve(modules, options = {}) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules, options);
  const verdict = certifyStartup(staged.args);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(staged.out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("super members read and assign through the parent's current prototype", () => {
  assert.deepEqual(original, {
    output:
      "square(shape 6 cm) shape/square base/square 2cm!square\n" +
      "true 6 shape 6*2,shape 6*3\n" +
      "true cm false undefined\n" +
      "square(patched 3 mm) relabelled/square patched 3*4 renamed/square 3mm!square\n",
    exports: {},
  });
});

test("a subclass using super members stays in place while its parent moves", () => {
  const { modules, observed } = splitAndObserve([{ id: "shape", members: ["Shape"] }]);
  assert.deepEqual(modules, ["entry.mjs", "main/shape.mjs"]);
  assert.deepEqual(observed, original);
});

test("peel the parent, its patches and the subclass using super members front to back", () => {
  const { modules, observed } = splitAndObserve(
    [
      { id: "shape", members: ["Shape"] },
      {
        id: "patches",
        imports: ["shape"],
        sourceMatches: [
          { match: 'Shape.prototype.unit = "cm";', claimStatement: true },
          { match: 'Shape.kind = "base";', claimStatement: true },
        ],
      },
      { id: "square", members: ["Square"], imports: ["shape"] },
    ],
    { chunkImports: ["shape", "patches", "square"], importOrder: ["shape", "patches", "square"] }
  );
  assert.deepEqual(modules, ["entry.mjs", "main/patches.mjs", "main/shape.mjs", "main/square.mjs"]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, member, reason, imports = ["main"]) {
  const staged = stageSelectorSpec(input, [{ id: "worker", members: [member], imports }]);
  const verdict = strictRefusal(staged.args);
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(staged.out), false);
}

test("refuse moving a super read ahead of the parent patch it observes", () => {
  rejectMove(
    'class Base {} Base.value = "set"; class Derived extends Base { static read() { return super.value; } } const seen = Derived.read(); export { seen };',
    "Derived",
    /entry exports resolve to different linked cells/
  );
});

function moveFixture(name, modules, flags = []) {
  const dir = path.join(import.meta.dirname, "../../fixtures", name);
  const staged = stageExistingSelectorSpec(path.join(dir, "entry.mjs"), modules, { flags });
  const verdict = flags.includes("--placement-only") ? placement(staged.args) : certifyStartup(staged.args);
  copyFileSync(path.join(dir, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  return {
    modules: verdict.modules.toSorted(),
    original: observeModule(path.join(dir, "consumer.mjs")),
    observed: observeModule(path.join(staged.out, "consumer.mjs")),
  };
}

test("move an expression statement whose classes use super with the binding it writes", () => {
  const {
    modules,
    original: before,
    observed,
  } = moveFixture(
    "wrapped_classes",
    [
      {
        id: "library",
        members: ["registry", "label"],
        sourceMatches: [
          {
            match:
              '(function () { class Base { constructor(size) { this.size = size; } describe() { return "base " + this.size; } } class Derived extends Base { constructor(size) { super(size * 2); } describe() { return "derived(" + super.describe() + ")"; } } this.Derived = Derived; }).apply(typeof globalThis < "u" ? registry : {});',
            claimStatement: true,
          },
        ],
      },
    ],
    ["--placement-only"]
  );
  assert.deepEqual(modules, ["entry.mjs", "main/library.mjs"]);
  assert.deepEqual(observed, before);
});

test("move a subclass whose constructor destructures a defaulted object with rest", () => {
  const {
    modules,
    original: before,
    observed,
  } = moveFixture("rest_constructor", [
    { id: "base", members: ["Base"] },
    { id: "widget", members: ["Widget"], imports: ["base"] },
  ]);
  assert.deepEqual(modules, ["entry.mjs", "main/base.mjs", "main/widget.mjs"]);
  assert.deepEqual(before, {
    output:
      'default a default b {"c":"default c"}\n' +
      'default a 2 {"c":3}\n' +
      "read a\nread c\n" +
      'default a undefined {"c":3}\n' +
      "TypeError\n",
    exports: {},
  });
  assert.deepEqual(observed, before);
});

test("a comma expression in a derived constructor throw runs after super", () => {
  const source =
    'class Base {}\nclass Broken extends Base { constructor() { throw (super(), { name: "TypeError" }); } }\n' +
    "export const result = (() => { try { new Broken(); } catch (error) { return error.name; } })();\n";
  const staged = stageSelectorSpec(source, [{ id: "broken", members: ["Base", "Broken"] }]);
  const verdict = certifyStartup(staged.args);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observeModule(staged.entry), { output: "", exports: { result: "TypeError" } });
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), { output: "", exports: { result: "TypeError" } });
});

test("move subclasses whose constructors branch around super, throw or read `this` before it", () => {
  const {
    modules,
    original: before,
    observed,
  } = moveFixture("super_prefix", [
    { id: "base", members: ["log", "Base"] },
    {
      id: "classes",
      members: ["Guarded", "Branching", "EarlyThis", "Selecting"],
      imports: ["base"],
    },
  ]);
  assert.deepEqual(modules, ["entry.mjs", "main/base.mjs", "main/classes.mjs"]);
  assert.deepEqual(before, {
    output:
      '{"value":"named"}\n' +
      "TypeError\n" +
      '{"value":"item-7","label":"item-7"}\n' +
      '{"value":"then","flag":true}\n' +
      '{"value":"else","flag":false}\n' +
      '{"value":"late"}\n' +
      "ReferenceError\n" +
      '{"value":"direct","same":true}\n' +
      '{"value":"late 1","text":"late 1","others":{"kept":2},"same":true}\n' +
      '{"value":3,"others":{"kept":4},"same":true}\n' +
      "base named,lenient,base item-7,then,base then,else,base else,base late," +
      "base direct,base late 1,base 3\n",
    exports: {},
  });
  assert.deepEqual(observed, before);
});

// Constructor lowering refusals remain covered with authored selector specs.
for (const [name, constructor, refusal] of [
  ["calls super twice", "constructor() { super(); super(); }", /unsupported linked expression Super/],
  [
    "calls super twice in an arm",
    "constructor(a) { if (a) { super(); super(); } else super(); }",
    /unsupported Super before super/,
  ],
  [
    "calls super again after a conditional call",
    "constructor(a) { if (a) super(); else super(); super(); }",
    /unsupported linked expression Super/,
  ],
  [
    "returns from an arm after super",
    "constructor(a) { if (a) { super(); return; } else super(); }",
    /unsupported ReturnStatement before super/,
  ],
  [
    "declares a var in an arm after super",
    "constructor(a) { if (a) { super(); var b = 1; } else super(); }",
    /unsupported var declaration after a conditional super call/,
  ],
  ["reads this in a default", "constructor(a = () => this) { super(a); }", /unsupported ThisExpression before super/],
]) {
  test(`refuse a constructor that ${name}`, () => {
    rejectMove(`class A {} class B extends A { ${constructor} } export { B };`, "B", refusal);
  });
}
