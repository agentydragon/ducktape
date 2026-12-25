import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { movedLeaf, certifyMove, refuseSchedule, stageMove, strictRefusal } from "../../check_move.mjs";

test("an opaque call can replace Object.defineProperty before its capture", () => {
  const source = "report(0); var defineProperty = Object.defineProperty;";
  refuseSchedule(source, [1], movedLeaf, ["--host-promise", "ecmascript"]);
  refuseSchedule(source, [1], movedLeaf);

  refuseSchedule(source, [1], movedLeaf, ["--host-promise", "object-prototype-own-absent:defineProperty"]);
});

test("an aliased write cannot cross the capture in either direction", () => {
  const alias = "var receiver = Object;";
  const write = 'receiver["defineProperty"] = () => 7;';
  const capture = "var saved = Object.defineProperty;";
  for (const [source, units] of [
    [[alias, write, capture], [2]],
    [
      [alias, capture, write],
      [0, 2],
    ],
  ]) {
    refuseSchedule(source.join("\n"), units, movedLeaf, ["--host-promise", "ecmascript"]);
  }
});

test("a refusal elsewhere does not blame a displaced capture", () => {
  // The second call passes the capture too, but it first fails to pass the first call.
  const source = "const saved = Math.min; report(0); report(1);";
  const { reason, refusal } = refuseSchedule(source, [2], movedLeaf, ["--host-promise", "ecmascript"]);
  assert.doesNotMatch(reason, /Math\.min/, JSON.stringify(refusal));
});

test("a literal initializer can cross the capture", async () => {
  const source = "const marker = 1; var saved = Object.defineProperty; export { marker, saved };";
  const { entry, operation, out } = stageMove(source, [1], movedLeaf);
  strictRefusal([entry, operation, out + "-unpromised"]);
  certifyMove(entry, operation, out, ["--host-promise", "ecmascript"]);
  const split = await import(path.join(out, "moved.mjs"));
  assert.equal(split.saved, Object.defineProperty);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(file);
    assert.equal(api.saved, Object.defineProperty);
    assert.equal(api.marker, 1);
  }
});

test("the stable Object.defineProperty read promise does not make calls pure", () => {
  const source = 'const target = {}; report(target); Object.defineProperty(target, "key", { value: 1 });';
  refuseSchedule(source, [0, 2], movedLeaf, ["--host-promise", "ecmascript"]);
});

test("without the promise, an accessor makes the property read observably reorderable", () => {
  const events = (source) => {
    const result = [];
    runInNewContext(
      `
        const nativeDefineProperty = Object.defineProperty;
        nativeDefineProperty(Object, "defineProperty", {
          configurable: true,
          get() {
            events.push("lookup");
            return nativeDefineProperty;
          },
        });
        function report() {
          events.push("report");
        }
        ${source}
      `,
      { events: result }
    );
    return result;
  };

  assert.deepEqual(events("report(); const defineProperty = Object.defineProperty;"), ["report", "lookup"]);
  assert.deepEqual(events("const defineProperty = Object.defineProperty; report();"), ["lookup", "report"]);
});

const read = "var chosen = sizes.large; export { chosen };";

const refused = {
  // Moving the read ahead of the write would read 2 instead of 3.
  "a write between the record and the read": "var sizes = { small: 1, large: 2 }; sizes.large = 3;",
  // `large` would come from `Object.prototype`, which the host may change.
  "a missing key": "var sizes = { small: 1 };",
};

for (const [name, record] of Object.entries(refused)) {
  test(`refuse a member read after ${name}`, () => {
    const units = name.startsWith("a write") ? [1, 3] : [1, 2];
    refuseSchedule(`report(0); ${record} ${read}`, units, movedLeaf);
  });
}

test("refuse a missing property read under an unrelated prototype-key promise", () => {
  const source = `report(0); var sizes = { small: 1 }; ${read}`;
  refuseSchedule(source, [1, 2], movedLeaf, ["--host-promise", "object-prototype-own-absent:other"]);
});

test("a prototype-key promise cannot hide an own field or a custom prototype", () => {
  for (const fields of ["small: 1, get large() { throw 1; }", "small: 1, __proto__: { get large() { throw 1; } }"]) {
    const source = `report(0); var sizes = { ${fields} }; ${read}`;
    refuseSchedule(source, [1, 2], movedLeaf, ["--host-promise", "object-prototype-own-absent:large"]);
  }
});

test("refuse a getter record ahead of a host call", () => {
  const source = `report(0); var sizes = { get large() { report(1); return 2; } }; ${read}`;
  refuseSchedule(source, [1, 2], movedLeaf);
});

// `SIDE_RESIZING_THRESHOLD = 2 * DEFAULT_TRANSFORM_HANDLE_SPACING`: the
// projection replaces a read of a known Number binding by its value.
const scaled = "var threshold = 2 * spacing; export { threshold };";

test("move Number arithmetic when a retained read projects in only one schedule", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "align-prefix-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    [
      'const options = { label: "short" };',
      "const label = options.label;",
      "const angle = Math.PI;",
      "const spacing = 3;",
      "const threshold = 2 * spacing;",
      "export { angle, label, threshold };",
    ].join("\n")
  );
  writeFileSync(
    operation,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "constants.mjs",
        units: [0, 2, 3, 4],
        importOrder: [],
        imports: { "entry.mjs": ["constants.mjs"] },
      },
    ])
  );
  strictRefusal([entry, operation, out + "-unpromised"]);
  certifyMove(entry, operation, out, ["--host-promise", "ecmascript"]);
  const expected = { output: "", exports: { angle: Math.PI, label: "short", threshold: 6 } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
  assert.deepEqual(observeModule(path.join(out, "constants.mjs")), {
    output: "",
    exports: { options: { label: "short" }, angle: Math.PI, threshold: 6 },
  });
});

test("refuse moving arithmetic before a getter that changes its supplier", () => {
  const source = `let spacing = 3;
    const options = { get label() { spacing = 7; return "short"; } };
    const label = options.label; const angle = Math.PI;
    const threshold = 2 * spacing; export { label, angle, threshold };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 3, 4], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "", exports: { label: "short", angle: Math.PI, threshold: 14 } });
  strictRefusal(["--host-promise", "ecmascript", entry, operation, out]);
});

test("refuse moving arithmetic ahead of its supplier even with a stable read", () => {
  const source = `const spacing = 3; const angle = Math.PI;
    const threshold = 2 * spacing; export { angle, threshold };`;
  const { entry, operation, out } = stageMove(source, [1, 2], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "", exports: { angle: Math.PI, threshold: 6 } });
  strictRefusal(["--host-promise", "ecmascript", entry, operation, out]);
});

// `2 * {}` calls `valueOf`, which the host may change.
test("refuse arithmetic over an object operand", () => {
  refuseSchedule(`report(0); var spacing = {}; ${scaled}`, [1, 2], movedLeaf);
});

for (const [name, source, units] of [
  ["a late const", 'report(0); const key = `[${prefix}]`; const prefix = "item"; export { key };', [1, 2]],
  [
    "a binding that a crossed call reassigns",
    'let prefix = "item"; function rename() { prefix = "other"; } rename(); const key = `[${prefix}]`; export { key };',
    [0, 1, 3],
  ],
  ["object coercion", "report(0); const prefix = {}; const key = `[${prefix}]`; export { key };", [1, 2]],
]) {
  test(`refuse a template over ${name}`, () => {
    refuseSchedule(source, units, movedLeaf);
  });
}

const absentKey = ["--host-promise", "object-prototype-own-absent:key"];

test("refuse a membership branch when the key could be present", () => {
  for (const [record, intervening, args] of [
    ["{}", "", []],
    ["{ __proto__: { key: 1 } }", "", absentKey],
    ["{}", "publish(props);", absentKey],
    ["{ key: undefined }", "", absentKey],
  ]) {
    const source = `report(0); var props = ${record}; ${intervening}
      var chosen = "key" in props ? fail() : 7; export { chosen };`;
    refuseSchedule(source, [1, intervening ? 3 : 2], movedLeaf, args);
  }
});
