import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "rename_binding");

function operations(entry, ops, out, flags = []) {
  const run = spawnSync(process.env.OPERATIONS, [...flags, entry, ops, out], {
    encoding: "utf8",
    env: { ...process.env, DEBUNDLE_LEAN_OUTPUT_AUDIT: "1" },
  });
  assert.ifError(run.error);
  return run;
}

test("renames follow moves, rewrite callable text and keep public names", () => {
  const out = path.join(process.env.TEST_TMPDIR, "rename-split");
  const run = operations(path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const receipt = JSON.parse(run.stdout).physicalSyntaxReadback;
  assert.equal(receipt.status, "verified");
  assert.equal(receipt.emittedModules, 3);
  assert.ok(receipt.units > 0);
  assert.ok(receipt.authoredNames > 0);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["counter.mjs", "entry.mjs", "values.mjs"]);
  const counter = readFileSync(path.join(out, "counter.mjs"), "utf8");
  assert.match(counter, /count \+= values\.length;/);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /settings as config/);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "3 6 12 11 bump\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("renamed functions and classes show the new name", () => {
  const named = path.join(import.meta.dirname, "fixtures", "rename_named");
  const out = path.join(process.env.TEST_TMPDIR, "rename-named");
  const run = operations(path.join(named, "entry.mjs"), path.join(named, "operations.json"), out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "box.mjs"), "utf8"), /class Box \{/);
  assert.deepEqual(observeModule(path.join(named, "consumer.mjs")), { output: "a B c d 4 4 6\n", exports: {} });
  copyFileSync(path.join(named, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), {
    output: "twice Box makeBox readBox 4 4 6\n",
    exports: {},
  });
});

test("a renamed class respells the references its body makes to itself", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-class-self-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  // `same`'s parameter shadows the class's own name, so its references keep the old spelling.
  writeFileSync(
    entry,
    "class B {\n" +
      "  static of(v) { return new B(v); }\n" +
      "  constructor(v) { this.v = v; }\n" +
      "  same(B) { return B; }\n" +
      "  next() { return B.of(this.v + 1); }\n" +
      "}\n" +
      "export { B };\n"
  );
  writeFileSync(
    ops,
    JSON.stringify([
      { op: "rename", module: "entry.mjs", binding: "B", to: "Box" },
      { source: "entry.mjs", target: "box.mjs", units: [0] },
    ])
  );
  const run = operations(entry, ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const box = readFileSync(path.join(out, "box.mjs"), "utf8");
  assert.match(box, /return new Box\(v\);/);
  assert.match(box, /same\(B\) \{ return B; \}/);
  assert.match(box, /return Box\.of\(this\.v \+ 1\);/);
  const { B } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual([B.name, B.of(1).next().v, B.of(1).same(7)], ["Box", 2, 7]);
});

for (const [name, source, rename, reason] of [
  [
    "a function an opaque statement declares",
    "const on = true; if (on) { var f = function () {}; } export { f };",
    { binding: "f", to: "g" },
    /opaque code makes/,
  ],
  [
    "a function a function body assigns",
    "let f; function init() { f = () => 1; } init(); export { f };",
    { binding: "f", to: "g" },
    /function body assigns/,
  ],
  ["an invalid name", "const a = 1; export { a };", { binding: "a", to: "class" }, /not a valid binding name/],
  ["a module binding", "const a = 1; const b = 2; export { a, b };", { binding: "a", to: "b" }, /already names/],
  ["a global the module reads", "const a = 1; console.log(a);", { binding: "a", to: "console" }, /already names/],
  [
    "capture by an inner binding",
    "const a = 1; export function f() { const y = 2; return a + y; }",
    { binding: "a", to: "y" },
    /already names/,
  ],
  ["a shorthand property", "const a = 1; export const o = { a };", { binding: "a", to: "b" }, /shorthand/],
  ["an inline export", "export const a = 1;", { binding: "a", to: "b" }, /inline export/],
  ["an unknown binding", "const a = 1; export { a };", { binding: "z", to: "b" }, /not a module-scope declaration/],
  ["a parameter", "export function f(p) { return p; }", { binding: "p", to: "q" }, /not a module-scope declaration/],
]) {
  test("refuse renaming " + name, () => {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-"));
    const entry = path.join(tmp, "entry.mjs");
    const ops = path.join(tmp, "operations.json");
    const out = path.join(tmp, "split");
    writeFileSync(entry, source);
    writeFileSync(ops, JSON.stringify([{ op: "rename", module: "entry.mjs", ...rename }]));
    const run = operations(entry, ops, out);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /^operation 1: /);
    assert.match(JSON.parse(run.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}

test("a graph module's binding renames inside an opaque body and a moved unit", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "rename-graph-"));
  const out = path.join(tmp, "split");
  writeFileSync(path.join(tmp, "main.mjs"), 'import { load, total } from "./lib.mjs";\nexport { load, total };\n');
  writeFileSync(
    path.join(tmp, "lib.mjs"),
    "const base = 40;\nexport function total() { return base + 2; }\nexport async function load() { return base; }\n"
  );
  const ops = path.join(tmp, "operations.json");
  writeFileSync(
    ops,
    JSON.stringify([
      { op: "rename", module: "lib.mjs", binding: "base", to: "offset" },
      { source: "lib.mjs", target: "base.mjs", units: [0] },
    ])
  );
  const run = operations(path.join(tmp, "main.mjs"), ops, out);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "lib.mjs"), "utf8"), /async function load\(\) \{ return offset; \}/);
  assert.match(readFileSync(path.join(out, "base.mjs"), "utf8"), /const offset = 40;/);
  const { load, total } = await import(path.join(out, "main.mjs"));
  assert.equal(total(), 42);
  assert.equal(await load(), 40);
});

function reflect(fn) {
  return { name: fn.name, text: Function.prototype.toString.call(fn) };
}

for (const [description, initializer] of [
  ["variable initializer", "const a = () => 42;"],
  ["assignment", "let a; a = function () { return 42; };"],
]) {
  test(`original inferred name is an admission condition for a ${description}`, async () => {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "inferred-name-"));
    const entry = path.join(tmp, "entry.mjs");
    const ops = path.join(tmp, "ops.json");
    writeFileSync(entry, `${initializer} export { a as get };`);
    writeFileSync(ops, JSON.stringify([{ op: "rename", module: "entry.mjs", binding: "a", to: "readable" }]));
    const legacy = path.join(tmp, "legacy");
    const accepted = operations(entry, ops, legacy);
    assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
    const original = reflect((await import(entry)).get);
    const emitted = reflect((await import(path.join(legacy, "entry.mjs"))).get);
    assert.equal(original.name, "a");
    assert.deepEqual(emitted, { name: "readable", text: original.text });
    const strict = path.join(tmp, "strict");
    const refused = operations(entry, ops, strict, ["--require-callable-source"]);
    assert.equal(refused.status, 1, refused.stdout + refused.stderr);
    assert.match(JSON.parse(refused.stdout).reason, /entry.mjs .*unit .*callable naming context changed/);
    assert.equal(existsSync(strict), false);
  });
}

test("moved methods, class and nested arrow retain source and names at native call sites", async () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "method-source-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "ops.json");
  writeFileSync(
    entry,
    [
      'const prefix = "😀";',
      "const table = { getter() { return () => this.getter.name; } };",
      "class Box { get label() { return prefix; } }",
      "export { table, Box };",
    ].join("\n")
  );
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units: [0, 1, 2] }]));
  const out = path.join(tmp, "strict");
  const accepted = operations(entry, ops, out, ["--placement-only", "--require-callable-source"]);
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  function observations({ table, Box }) {
    const nested = table.getter();
    return [
      reflect(Box),
      reflect(table.getter),
      reflect(nested),
      reflect(Object.getOwnPropertyDescriptor(Box.prototype, "label").get),
      nested(),
      new Box().label,
    ];
  }
  const original = observations(await import(entry));
  assert.deepEqual(
    original.slice(0, 4).map((f) => f.name),
    ["Box", "getter", "", "get label"]
  );
  assert.deepEqual(observations(await import(path.join(out, "entry.mjs"))), original);
});

test("each physical import alias resolves to its own live cell before comparing names", async () => {
  async function stage(label, localName, imported, body, publicBinding = "counter", publicName = "live") {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, label));
    const decl = label === "original" ? "x" : "counter";
    writeFileSync(
      path.join(dir, "lib.mjs"),
      [
        `let ${decl} = 1;`,
        "let spare = 1;",
        `function advance() { ${decl}++; }`,
        `export { ${decl} as value, spare as other, advance, ${publicBinding === "counter" ? decl : publicBinding} as ${publicName} };`,
      ].join("\n")
    );
    const entry = path.join(dir, "entry.mjs");
    writeFileSync(
      entry,
      `import { ${imported} as ${localName}, advance } from "./lib.mjs";\n${body}\nexport { advance };`
    );
    const ns = await import(entry);
    const before = ns.read(7);
    ns.advance();
    return { dir, observation: [before, ns.read(7), (await import(path.join(dir, "lib.mjs"))).live] };
  }
  const original = await stage("original", "short", "value", "export function read(local) { return short; }");
  assert.deepEqual(original.observation, [1, 2, 2]);
  const display = path.join(original.dir, "display.json");
  writeFileSync(
    display,
    JSON.stringify([
      ["entry.mjs", [["short", "descriptive"]]],
      ["lib.mjs", [["x", "counter"]]],
    ])
  );

  for (const [label, imported, body, publicBinding, observation, refusal, presentationRefusal, publicName] of [
    ["fresh", "value", "export function read(local) { return descriptive; }", "counter", [1, 2, 2]],
    [
      "extra-rename",
      "value",
      "export function read(arg) { return descriptive; }",
      "counter",
      [1, 2, 2],
      undefined,
      /executable syntax/,
    ],
    [
      "changed-body",
      "value",
      "export function read(local) { return descriptive + 1; }",
      "counter",
      [2, 3, 2],
      undefined,
      /executable syntax/,
    ],
    [
      "renamed-public",
      "value",
      "export function read(local) { return descriptive; }",
      "counter",
      [1, 2, undefined],
      /public exports/,
      undefined,
      "historical",
    ],
    [
      "wrong-import",
      "other",
      "export function read(arg) { return descriptive; }",
      "counter",
      [1, 1, 2],
      /resolved binding/,
    ],
    [
      "captured",
      "value",
      "export function read(descriptive) { return descriptive; }",
      "counter",
      [7, 7, 2],
      /resolved binding/,
    ],
    [
      "wrong-export",
      "value",
      "export function read(arg) { return descriptive; }",
      "spare",
      [1, 2, 1],
      /public exports/,
    ],
  ]) {
    const candidate = await stage(label, "descriptive", imported, body, publicBinding, publicName);
    assert.deepEqual(candidate.observation, observation);
    for (const [mode, reason] of [
      ["--physical-bindings", refusal],
      ["--physical-presentation", refusal || presentationRefusal],
    ]) {
      const args = [mode, original.dir, candidate.dir];
      if (mode === "--physical-presentation") args.push(display);
      const result = spawnSync(process.env.BINDING_PROBE, args, { encoding: "utf8" });
      assert.ifError(result.error);
      assert.equal(result.status, reason ? 1 : 0, label + ": " + result.stdout + result.stderr);
      if (reason) assert.match(result.stderr, reason);
    }
  }
});

test("the authored class display reaches its self-reference while preserving its public name and shadowing parameter", async () => {
  function stage(name, self, nested) {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-scope-"));
    writeFileSync(path.join(dir, "lib.mjs"), "let a = 0; let b = 1; let c = 2; export { a, b, c };");
    writeFileSync(
      path.join(dir, "entry.mjs"),
      `import "./lib.mjs";
class ${name} { static self() { return ${self}; } static local(${nested}) { return ${nested}; } }
export { ${name} as Public };`
    );
    return dir;
  }
  const original = stage("Internal", "Internal", "Internal");
  const display = path.join(original, "display.json");
  writeFileSync(display, JSON.stringify([["entry.mjs", [["Internal", "Readable"]]]]));
  for (const [dir, passes] of [
    [stage("Readable", "Readable", "Internal"), true],
    [stage("Readable", "Readable", "Readable"), false],
  ]) {
    const a = (await import(path.join(original, "entry.mjs"))).Public;
    const b = (await import(path.join(dir, "entry.mjs"))).Public;
    assert.deepEqual([a.self() === a, b.self() === b, a.local(8), b.local(8)], [true, true, 8, 8]);
    assert.deepEqual([a.name, b.name], ["Internal", "Readable"]);
    const result = spawnSync(process.env.BINDING_PROBE, ["--physical-presentation", original, dir, display], {
      encoding: "utf8",
    });
    assert.ifError(result.error);
    assert.equal(result.status, passes ? 0 : 1, result.stdout + result.stderr);
    if (!passes) assert.match(result.stderr, /executable syntax/);
  }
});
