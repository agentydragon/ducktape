import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { binding, sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

function refuseSchedule(source, selectors, options = {}) {
  const spec = stageSpec(source, selectors, options);
  const verdict = strictRefusal(specArgs(spec));
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  return verdict;
}

test("an opaque call can replace Object.defineProperty before its capture", () => {
  const source = "report(0); var defineProperty = Object.defineProperty;";
  refuseSchedule(source, [binding("defineProperty")], { host: { builtins: ["ecmascript"] } });
  refuseSchedule(source, [binding("defineProperty")]);
});

test("an aliased write cannot cross the capture in either direction", () => {
  const alias = "var receiver = Object;";
  const write = 'receiver["defineProperty"] = () => 7;';
  const capture = "var saved = Object.defineProperty;";
  for (const [source, selectors] of [
    [[alias, write, capture], [binding("saved")]],
    [
      [alias, capture, write],
      [binding("receiver"), sourceMatch(write)],
    ],
  ]) {
    refuseSchedule(source.join("\n"), selectors, { host: { builtins: ["ecmascript"] } });
  }
});

test("a refusal elsewhere does not blame a displaced capture", () => {
  // The second call passes the capture too, but it first fails to pass the first call.
  const source = "const saved = Math.min; report(0); report(1);";
  const { reason, refusal } = refuseSchedule(source, [sourceMatch("report(1);")], {
    host: { builtins: ["ecmascript"] },
  });
  assert.doesNotMatch(reason, /Math\.min/, JSON.stringify(refusal));
});

test("a literal initializer can cross the capture", async () => {
  const source = "const marker = 1; var saved = Object.defineProperty; export { marker, saved };";
  const spec = stageSpec(source, [binding("saved")], { host: { builtins: ["ecmascript"] } });
  const { entry, out } = spec;
  const unpromised = stageSpec(source, [binding("saved")], { host: { builtins: [] } });
  strictRefusal(specArgs(unpromised, [], unpromised.out + "-unpromised"));
  certifyStartup(specArgs(spec));
  const split = await import(path.join(out, "main", "moved.mjs"));
  assert.equal(split.saved, Object.defineProperty);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(file);
    assert.equal(api.saved, Object.defineProperty);
    assert.equal(api.marker, 1);
  }
});

test("the stable Object.defineProperty read promise does not make calls pure", () => {
  const source = 'const target = {}; report(target); Object.defineProperty(target, "key", { value: 1 });';
  refuseSchedule(source, [binding("target"), sourceMatch('Object.defineProperty(target, "key", { value: 1 });')], {
    host: { builtins: ["ecmascript"] },
  });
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
    refuseSchedule(`report(0); ${record} ${read}`, [binding("sizes"), binding("chosen")]);
  });
}

test("refuse a missing property read after a call that can extend the prototype", () => {
  const source = `report(0); var sizes = { small: 1 }; ${read}`;
  refuseSchedule(source, [binding("sizes"), binding("chosen")], { host: { builtins: ["ecmascript"] } });
});

test("standard built-ins cannot hide an own field or a custom prototype", () => {
  for (const fields of ["small: 1, get large() { throw 1; }", "small: 1, __proto__: { get large() { throw 1; } }"]) {
    const source = `report(0); var sizes = { ${fields} }; ${read}`;
    refuseSchedule(source, [binding("sizes"), binding("chosen")], { host: { builtins: ["ecmascript"] } });
  }
});

test("refuse a getter record ahead of a host call", () => {
  const source = `report(0); var sizes = { get large() { report(1); return 2; } }; ${read}`;
  refuseSchedule(source, [binding("sizes"), binding("chosen")]);
});

// `SIDE_RESIZING_THRESHOLD = 2 * DEFAULT_TRANSFORM_HANDLE_SPACING`: the
// projection replaces a read of a known Number binding by its value.
const scaled = "var threshold = 2 * spacing; export { threshold };";

test("move Number arithmetic when a retained read projects in only one schedule", () => {
  const source = [
    'const options = { label: "short" };',
    "const label = options.label;",
    "const angle = Math.PI;",
    "const spacing = 3;",
    "const threshold = 2 * spacing;",
    "export { angle, label, threshold };",
  ].join("\n");
  const spec = stageSpec(
    source,
    ["options", "angle", "spacing", "threshold"].map((name) => binding(name)),
    {
      owner: "constants",
      host: { builtins: ["ecmascript"] },
    }
  );
  const { entry, out } = spec;
  const unpromised = stageSpec(
    source,
    ["options", "angle", "spacing", "threshold"].map((name) => binding(name)),
    {
      owner: "constants",
    }
  );
  strictRefusal(specArgs(unpromised, [], unpromised.out + "-unpromised"));
  certifyStartup(specArgs(spec));
  const expected = { output: "", exports: { angle: Math.PI, label: "short", threshold: 6 } };
  assert.deepEqual(observeModule(entry), expected);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), expected);
  assert.deepEqual(observeModule(path.join(out, "main", "constants.mjs")), {
    output: "",
    exports: { options: { label: "short" }, angle: Math.PI, threshold: 6 },
  });
});

test("refuse moving arithmetic before a getter that changes its supplier", () => {
  const source = `let spacing = 3;
    const options = { get label() { spacing = 7; return "short"; } };
    const label = options.label; const angle = Math.PI;
    const threshold = 2 * spacing; export { label, angle, threshold };`;
  const spec = stageSpec(
    source,
    ["spacing", "options", "angle", "threshold"].map((name) => binding(name)),
    {
      host: { builtins: ["ecmascript"] },
    }
  );
  const { entry } = spec;
  assert.deepEqual(observeModule(entry), { output: "", exports: { label: "short", angle: Math.PI, threshold: 14 } });
  strictRefusal(specArgs(spec));
});

test("refuse moving arithmetic ahead of its supplier even with a stable read", () => {
  const source = `const spacing = 3; const angle = Math.PI;
    const threshold = 2 * spacing; export { angle, threshold };`;
  const spec = stageSpec(source, [binding("angle"), binding("threshold")], { host: { builtins: ["ecmascript"] } });
  const { entry } = spec;
  assert.deepEqual(observeModule(entry), { output: "", exports: { angle: Math.PI, threshold: 6 } });
  strictRefusal(specArgs(spec));
});

// `2 * {}` calls `valueOf`, which the host may change.
test("refuse arithmetic over an object operand", () => {
  refuseSchedule(`report(0); var spacing = {}; ${scaled}`, [binding("spacing"), binding("threshold")]);
});

for (const [name, source, selectors] of [
  ["a late const", 'report(0); const key = `[${prefix}]`; const prefix = "item"; export { key };', ["key", "prefix"]],
  [
    "a binding that a crossed call reassigns",
    'let prefix = "item"; function rename() { prefix = "other"; } rename(); const key = `[${prefix}]`; export { key };',
    ["prefix", "rename", "key"],
  ],
  ["object coercion", "report(0); const prefix = {}; const key = `[${prefix}]`; export { key };", ["prefix", "key"]],
]) {
  test(`refuse a template over ${name}`, () => {
    refuseSchedule(
      source,
      selectors.map((name) => binding(name))
    );
  });
}

const ecmascript = { host: { builtins: ["ecmascript"] } };

test("refuse a membership branch when the key could be present", () => {
  for (const [record, intervening, args] of [
    ["{}", "", {}],
    ["{ __proto__: { key: 1 } }", "", ecmascript],
    ["{}", "publish(props);", ecmascript],
    ["{ key: undefined }", "", ecmascript],
  ]) {
    const source = `report(0); var props = ${record}; ${intervening}
      var chosen = "key" in props ? fail() : 7; export { chosen };`;
    refuseSchedule(source, [binding("props"), binding("chosen")], args);
  }
});
