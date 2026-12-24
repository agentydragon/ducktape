import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedLeaf,
  certifyMove,
  previewAfterRefusal,
  previewMove,
  refuseSchedule,
  stageMove,
  stageConsumer,
  strictRefusal,
} from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "stable_member_read");
const host = path.join(import.meta.dirname, "../../fixtures", "computed_initializer", "host.mjs");

test("move reads of a record literal's own data properties ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "stable-member-read");
  const verdict = previewAfterRefusal([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], {
    level: "up-to-stop",
    stop: "report",
  });
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output:
      '["sizes"]\n2 1 3 {"small":1,"large":2} {"thin":100,"bold":1000}\n' + 'dark true null undefined dark {"ink":1}\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

test("an opaque call can replace Object.defineProperty before its capture", () => {
  const source = "report(0); var defineProperty = Object.defineProperty;";
  assert.match(
    refuseSchedule(source, [1], movedLeaf, ["--host-promise", "ecmascript"]).reason,
    /reads Object\.defineProperty/
  );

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
    const verdict = refuseSchedule(source.join("\n"), units, movedLeaf, ["--host-promise", "ecmascript"]);
    assert.match(verdict.reason, /reads Object\.defineProperty/);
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

test("a fresh record can move without assuming the method is stable", async () => {
  const source = "var saved = Object.defineProperty; const record = { size: 1 }; export { record, saved };";
  const { entry, emitted } = previewMove(source, [1], movedLeaf, { level: "up-to-stop", stop: "Object" });
  for (const file of [entry, emitted]) {
    const api = await import(file);
    assert.equal(api.saved, Object.defineProperty);
    assert.deepEqual(api.record, { size: 1 });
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

// Each case moves the record and the read `chosen` past `report`. The record
// is allocation-only, so the read is what the check judges.
const read = "var chosen = sizes.large; export { chosen };";

function observeRead(source, flags = [], key = "chosen") {
  const { entry, emitted } = previewMove(source, [1, 2], movedLeaf, { level: "up-to-stop", stop: "report" }, flags);
  // JSON omits undefined properties. Import by name so a missing export fails to link.
  const observe = (file) => {
    const consumer = path.join(path.dirname(file), "consumer.mjs");
    writeFileSync(
      consumer,
      `import { ${key} as value } from "./entry.mjs"; export { value }; export const kind = typeof value;`
    );
    return observeModule(consumer, host);
  };
  const original = observe(entry);
  assert.equal(original.output, "[0]\n");
  assert.ok(original.exports);
  assert.equal(original.exports.kind, typeof original.exports.value);
  assert.deepEqual(observe(emitted), original);
  return original.exports.value;
}

const accepted = {
  "a Number field": ["{ small: 1, large: 2 }", 2],
  "a string field": ['{ small: 1, large: "wide" }', "wide"],
  "a boolean field": ["{ small: 1, large: false }", false],
  "a null field": ["{ large: null }", null],
  "an undefined field": ["{ large: undefined }", undefined],
  // Fields that are not primitive literals get no fact but may sit beside the read one.
  "a mixed record": ['{ small: { inner: 1 }, large: "wide", pick: () => sizes.small }', "wide"],
};

for (const [name, [record, expected]] of Object.entries(accepted)) {
  test(`move a record and its read past a host call: ${name}`, () => {
    assert.equal(observeRead(`report(0); var sizes = ${record}; ${read}`), expected);
  });
}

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

test("move a missing property read under the matching prototype-key promise", () => {
  const source = `report(0); var sizes = { small: 1 }; ${read}`;
  const promise = ["--host-promise", "object-prototype-own-absent:large"];
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "absent-field-"));
  const entry = path.join(dir, "entry.mjs");
  const operation = path.join(dir, "move.json");
  const out = path.join(dir, "split");
  writeFileSync(entry, source + " export const missing = chosen === undefined;");
  writeFileSync(
    operation,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units: [1, 2],
        importOrder: [],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ])
  );
  previewAfterRefusal([...promise, entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original.exports, { missing: true });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse a missing property read under an unrelated prototype-key promise", () => {
  const source = `report(0); var sizes = { small: 1 }; ${read}`;
  refuseSchedule(source, [1, 2], movedLeaf, ["--host-promise", "object-prototype-own-absent:other"]);
});

for (const [field, access] of [
  ["{ inner: 2 }", "api.chosen.inner"],
  ["() => 2", "api.chosen()"],
]) {
  test(`preserve the identity of a fresh own field: ${field}`, () => {
    for (const flags of [[], ["--host-promise", "object-prototype-own-absent:large"]]) {
      const source = `report(0); var sizes = { small: 1, large: ${field} }; ${read} export { sizes };`;
      const { entry, emitted } = previewMove(source, [1, 2], movedLeaf, { level: "up-to-stop", stop: "report" }, flags);
      for (const file of [entry, emitted]) {
        const consumer = stageConsumer(
          file,
          `
          export const same = api.sizes.large === api.chosen;
          export const value = ${access};
          api.chosen.extra = 7;
          export const extra = api.sizes.large.extra;
        `
        );
        assert.deepEqual(observeModule(consumer, host), {
          output: "[0]\n",
          exports: { same: true, value: 2, extra: 7 },
        });
      }
    }
  });
}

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

test("move Number arithmetic over a known binding past a host call", () => {
  assert.equal(observeRead(`report(0); var spacing = 2; ${scaled}`, [], "threshold"), 4);
});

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

test("move a template and a concatenation of initialized const strings", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "derived-strings-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    entry,
    [
      'report("before");',
      'const prefix = "item";',
      "const key = `[${prefix}]`;",
      'const label = key + ":" + prefix;',
      "export { label };",
    ].join("\n")
  );
  writeFileSync(
    operation,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "labels.mjs",
        units: [1, 2, 3],
        importOrder: [],
        imports: { "entry.mjs": ["labels.mjs"] },
      },
    ])
  );
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: '["before"]\n', exports: { label: "[item]:item" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("move a template over a let that nothing reassigns", () => {
  const source = 'report(0); let prefix = "item"; const key = `[${prefix}]`; export { key };';
  assert.equal(observeRead(source, [], "key"), "[item]");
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

for (const [label, fields, branch, args, expected] of [
  ["branch on an own undefined field", "key: undefined", '("key" in props) ? 7 : fail()', [], 7],
  ["branch on an absent field", "size: 24", '("key" in props) ? fail() : 7', absentKey, 7],
  ["test for an absent field", "size: 24", '"key" in props', absentKey, false],
]) {
  test(`move a membership check past a host call: ${label}`, () => {
    const source = `report(0); var props = { ${fields} }; var chosen = ${branch}; export { chosen };`;
    assert.equal(observeRead(source, args), expected);
  });
}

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
