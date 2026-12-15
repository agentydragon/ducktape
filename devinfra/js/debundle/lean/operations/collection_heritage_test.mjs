import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

function split(source, expected = 0) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "heritage-"));
  function write(name, text) {
    const file = path.join(root, name);
    writeFileSync(file, text);
    return file;
  }
  const entry = write("entry.mjs", `const answer = 3; export { answer };\n${source}`);
  const ops = write("ops.json", JSON.stringify([{ source: "entry.mjs", target: "answer.mjs", units: [0] }]));
  const out = path.join(root, "out");
  const flags = ["--host-promise", "ecmascript", "--lower-all"];
  const run = spawnSync(process.env.OPERATIONS, [...flags, entry, ops, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expected, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(existsSync(out), expected === 0);
  if (expected === 0) {
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  }
  return { verdict, files: [entry, path.join(out, "entry.mjs")] };
}

for (const base of [Map, Set]) {
  test(`declare a subclass of ${base.name}`, async () => {
    const { files } = split(`class Child extends ${base.name} {} export { Child };`);
    for (const file of files) {
      const { Child, answer } = await import(pathToFileURL(file));
      assert.equal(answer, 3);
      assert.equal(Object.getPrototypeOf(Child), base);
      assert.equal(Object.getPrototypeOf(Child.prototype), base.prototype);
    }
  });
}

for (const name of ["Map", "Set"]) {
  test(`${name} heritage keeps the previously evaluated alias and both live parents`, () => {
    split(`
      let Parent = ${name};
      const Alias = Parent;
      class Child extends Alias {}
      Parent = class Replacement {};
      class Other extends Parent {}
      if (Object.getPrototypeOf(Child) !== ${name}) throw 1;
      if (Object.getPrototypeOf(Child.prototype) !== ${name}.prototype) throw 2;
      if (Object.getPrototypeOf(Other) !== Parent) throw 3;
      if (Object.getPrototypeOf(Other.prototype) !== Parent.prototype) throw 4;
      if (Child.prototype.constructor !== Child) throw 5;
    `);
  });

  test(`an inherited static read cannot assume a missing property on ${name}`, () => {
    const { verdict } = split(`class Child extends ${name} {} Child.unknown;`, 1);
    assert.match(verdict.reason, /property lookup reaches a host constructor/);
  });

  test(`empty ${name} subclasses use the most-derived prototype and collection storage`, async () => {
    const { files } = split(`
      class Cache extends ${name} {}
      const item = new Cache();
      if (Object.getPrototypeOf(item) !== Cache.prototype || item.constructor !== Cache) throw 1;
      const second = new Cache();
      if (item.has(7)) throw 2;
      ${name === "Map" ? "second.set(7, 42)" : "second.add(7)"};
      if (!second.has(7) || item.has(7)) throw 3;
      export { Cache, item, second };
    `);
    for (const file of files) {
      const { Cache, item, second } = await import(pathToFileURL(file));
      assert.equal(Object.getPrototypeOf(item), Cache.prototype);
      assert.equal(item.constructor, Cache);
      assert.equal(item.size, 0);
      assert.equal(second.size, 1);
      assert.equal(second.has(7), true);
      assert.ok(item instanceof (name === "Map" ? Map : Set));
    }
  });

  test(`explicit super keeps the ${name} parent and forwards the final new target`, async () => {
    const { files } = split(`
      let Parent = ${name};
      class Child extends Parent {
        constructor() { super(); }
        get ${name === "Map" ? "set" : "add"}() { throw 1; }
      }
      Parent = class Replacement {};
      class Leaf extends Child {}
      class Other extends Parent {}
      const item = new Leaf();
      if (Object.getPrototypeOf(item) !== Leaf.prototype || item.constructor !== Leaf) throw 2;
      if (item.has(0)) throw 3;
      if (Object.getPrototypeOf(new Other()) !== Other.prototype) throw 4;
      export { Leaf, item, Other };
    `);
    for (const file of files) {
      const { Leaf, item, Other } = await import(pathToFileURL(file));
      const base = name === "Map" ? Map : Set;
      assert.equal(Object.getPrototypeOf(item), Leaf.prototype);
      assert.equal(item.constructor, Leaf);
      assert.equal(item.size, 0);
      assert.ok(item instanceof base);
      assert.ok(!(new Other() instanceof base));
    }
  });

  test(`${name} subclass propagates throws before and after construction`, async () => {
    for (const body of ["super(fail());", "super(); fail();"]) {
      const { files, verdict } = split(
        `function fail() { throw 7; }
         class Child extends ${name} { constructor() { ${body} } }
         new Child();`,
        1
      );
      assert.equal(verdict.reference.end, "threw");
      await assert.rejects(import(pathToFileURL(files[0])), (value) => value === 7);
    }
  });

  test(`${name} subclass arguments require iterable semantics`, () => {
    const { verdict } = split(`class Child extends ${name} {} new Child([]);`, 1);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reason, /collection subclass arguments are not modeled/);
  });

  test(`a lexical ${name} binding takes precedence over the intrinsic`, () => {
    split(`class ${name} {} class Child extends ${name} {}
      if (Object.getPrototypeOf(Child) !== ${name}) throw 1;`);
    const { verdict } = split(`const ${name} = () => 1; class Child extends ${name} {}`, 1);
    assert.equal(verdict.reference.end, "stopped");
  });
}

test("invalid and proxy parents cannot take the intrinsic shortcut", () => {
  const bad = split("function Parent() {} Parent.prototype = 1; class Child extends Parent {}", 1);
  assert.equal(bad.verdict.reference.end, "stopped");
  split("const Parent = new Proxy(Map, {}); class Child extends Parent {}", 1);
});
