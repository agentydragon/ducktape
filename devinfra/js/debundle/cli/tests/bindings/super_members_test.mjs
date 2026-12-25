import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "super_members");

function move(source, operations, out, expectedExit, flags = []) {
  const run = spawnSync(process.env.DEBUNDLE, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function splitAndObserve(operations) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "super-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const verdict = move(path.join(fixture, "entry.mjs"), log, out, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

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
  const { modules, observed } = splitAndObserve(operations.slice(0, 1));
  assert.deepEqual(modules, ["entry.mjs", "shape.mjs"]);
  assert.deepEqual(observed, original);
});

test("peel the parent, its patches and the subclass using super members front to back", () => {
  const { modules, observed } = splitAndObserve(operations);
  assert.deepEqual(modules, ["entry.mjs", "patches.mjs", "shape.mjs", "square.mjs"]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, units, importOrder, reason) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "super-refusal-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  writeFileSync(
    log,
    JSON.stringify([
      { source: "entry.mjs", target: "worker.mjs", units, importOrder, imports: { "entry.mjs": ["worker.mjs"] } },
    ])
  );
  assert.match(move(source, log, out, 1).reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse moving a super read ahead of the parent patch it observes", () => {
  rejectMove(
    'class Base {} Base.value = "set";' +
      " class Derived extends Base { static read() { return super.value; } }" +
      " const seen = Derived.read(); export { seen };",
    [2, 3],
    ["entry.mjs"],
    /entry exports resolve to different linked cells/
  );
});

function moveFixture(name, operations, flags = []) {
  const dir = path.join(import.meta.dirname, "../../fixtures", name);
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, `${name}-`));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const verdict = move(path.join(dir, "entry.mjs"), log, out, 0, flags);
  copyFileSync(path.join(dir, "consumer.mjs"), path.join(out, "consumer.mjs"));
  return {
    modules: verdict.modules.toSorted(),
    original: observeModule(path.join(dir, "consumer.mjs")),
    observed: observeModule(path.join(out, "consumer.mjs")),
  };
}

test("move an expression statement whose classes use super with the binding it writes", () => {
  const { modules, original, observed } = moveFixture(
    "wrapped_classes",
    [
      {
        source: "entry.mjs",
        target: "library.mjs",
        units: [0, 1],
        importOrder: [],
        imports: { "entry.mjs": ["library.mjs"] },
      },
    ],
    ["--placement-only"]
  );
  assert.deepEqual(modules, ["entry.mjs", "library.mjs"]);
  assert.deepEqual(observed, original);
});

test("move a subclass whose constructor destructures a defaulted object with rest", () => {
  const { modules, original, observed } = moveFixture("rest_constructor", [
    { source: "entry.mjs", target: "base.mjs", units: [0], importOrder: [], imports: { "entry.mjs": ["base.mjs"] } },
    {
      source: "entry.mjs",
      target: "widget.mjs",
      units: [1],
      importOrder: ["base.mjs"],
      imports: { "entry.mjs": ["base.mjs", "widget.mjs"] },
    },
  ]);
  assert.deepEqual(modules, ["base.mjs", "entry.mjs", "widget.mjs"]);
  assert.deepEqual(original, {
    output:
      'default a default b {"c":"default c"}\n' +
      'default a 2 {"c":3}\n' +
      "read a\nread c\n" +
      'default a undefined {"c":3}\n' +
      "TypeError\n",
    exports: {},
  });
  assert.deepEqual(observed, original);
});

test("a comma expression in a derived constructor throw runs after super", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "super-throw-sequence-"));
  const source = path.join(root, "entry.mjs");
  const consumer = path.join(root, "consumer.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    source,
    'class Base {}\nclass Broken extends Base { constructor() { throw (super(), new TypeError("blocked")); } }\nexport { Broken };\n'
  );
  writeFileSync(
    consumer,
    'import { Broken } from "./entry.mjs";\n' +
      "try { new Broken(); } catch (error) { console.log(error.name, error.message); }\n"
  );
  writeFileSync(
    log,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "broken.mjs",
        units: [0, 1],
        importOrder: [],
        imports: { "entry.mjs": ["broken.mjs"] },
      },
    ])
  );

  const verdict = move(source, log, out, 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  copyFileSync(consumer, path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), observeModule(consumer));
  assert.deepEqual(observeModule(consumer), { output: "TypeError blocked\n", exports: {} });
});

test("move subclasses whose constructors branch around super, throw or read `this` before it", () => {
  const { modules, original, observed } = moveFixture("super_prefix", [
    { source: "entry.mjs", target: "base.mjs", units: [0, 1], importOrder: [], imports: { "entry.mjs": ["base.mjs"] } },
    {
      source: "entry.mjs",
      target: "classes.mjs",
      units: [2, 3, 4, 5],
      importOrder: ["base.mjs"],
      imports: { "entry.mjs": ["base.mjs", "classes.mjs"] },
    },
  ]);
  assert.deepEqual(modules, ["base.mjs", "classes.mjs", "entry.mjs"]);
  assert.deepEqual(original, {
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
  assert.deepEqual(observed, original);
});

// The model has one superclass call on each path of a constructor, and runs an arm's statements after it in an arrow.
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
])
  test(`refuse a constructor that ${name}`, () => {
    rejectMove(`class A {} class B extends A { ${constructor} } export { B };`, [0], [], refusal);
  });
