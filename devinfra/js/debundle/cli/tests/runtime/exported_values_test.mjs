import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { standardBuiltins } from "../../check_move.mjs";

async function split(name, flags = []) {
  const input = path.join(import.meta.dirname, "../../fixtures", "exported_values", name);
  const out = path.join(process.env.TEST_TMPDIR, name);
  const entry = path.join(input, "entry.mjs");
  const run = spawnSync(process.env.DEBUNDLE, [...flags, entry, path.join(input, "operations.json"), out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.ok(JSON.parse(run.stdout).modules.includes("helper.mjs"));
  await assert.rejects(import(path.join(input, "helper.mjs")), { code: "ERR_MODULE_NOT_FOUND" });
  const emitted = path.join(out, "entry.mjs");
  const entries = [await import(entry), await import(emitted)];
  const helper = await import(path.join(out, "helper.mjs"));
  return { helper, entries, emitted };
}

for (const name of ["snapshot", "live"]) {
  test(`the ${name} default after a call to the moved writer`, async () => {
    const { entries } = await split(name);
    for (const api of entries) {
      assert.equal(api.default, 1);
      for (const [length, valid] of [
        [0, true],
        [3, true],
        [2 ** 53 - 1, true],
        [2 ** 53, false],
        [3.5, false],
        ["3", false],
        [-1, false],
      ]) {
        let reads = 0;
        const item = {
          get length() {
            reads++;
            return length;
          },
        };
        assert.equal(api.measure(item), valid);
        assert.equal(reads, 1);
        assert.equal(api.default, name === "live" ? length : 1);
      }
      assert.equal(
        api.measure((x) => x),
        false
      );
    }
  });
}

test("a moved function calls the original default provider", async () => {
  const { helper, entries, emitted } = await split("provider");
  assert.equal(helper.unique, entries[1].default);
  const cjs = spawnSync(process.execPath, ["--input-type=commonjs", "--check"], { input: readFileSync(emitted) });
  assert.equal(cjs.status, 1);
  assert.match(cjs.stderr.toString(), /SyntaxError/);
  for (const { default: unique } of entries) {
    const a = {};
    const b = {};
    const input = Object.freeze([-0, 0, NaN, NaN, a, a, b, b]);
    const result = unique(input);
    assert.deepEqual(result, [0, NaN, a, b]);
    assert.equal(result[2], a);
    assert.equal(result[3], b);
    assert.notEqual(result, unique(input));
  }
});

test("the moved function saves the method at import but reads .call at invocation", async () => {
  const { helper, entries } = await split("saved_method", standardBuiltins);
  assert.equal(helper.format, entries[1].default);
  for (const { default: format } of entries) {
    assert.equal(format.name, "format");
    assert.equal(format.length, 2);
    assert.equal(format(["a", "b"]), "a,b");
    assert.equal(format(["a", "b"], "~"), "a~b");
    const events = [];
    const thrown = {};
    let writes = 0;
    const first = {
      toString() {
        assert.equal(this, first);
        writes++;
        events.push("first");
        return "one";
      },
    };
    const second = {
      toString() {
        assert.equal(this, second);
        writes += 10;
        events.push("second");
        throw thrown;
      },
    };
    const items = new Proxy(
      { length: 2, 0: first, 1: second },
      {
        get(target, key, receiver) {
          assert.equal(receiver, items);
          events.push(key);
          return target[key];
        },
      }
    );
    const saved = Array.prototype.join;
    try {
      Array.prototype.join = () => "replacement";
      Object.defineProperty(saved, "call", {
        configurable: true,
        get() {
          events.push("call");
          return function (array, separator) {
            assert.equal(this, saved);
            assert.equal(array, items);
            assert.equal(separator, "|");
            return Reflect.apply(saved, array, [separator]);
          };
        },
      });
      assert.equal(format(null, "|"), "");
      assert.equal(format(undefined, "|"), "");
      assert.throws(
        () => format(items, "|"),
        (error) => error === thrown
      );
    } finally {
      delete saved.call;
      Array.prototype.join = saved;
    }
    assert.deepEqual(events, ["call", "length", "0", "first", "1", "second"]);
    assert.equal(writes, 11);
  }
});
