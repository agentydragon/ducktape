import assert from "node:assert/strict";
import { test } from "node:test";
import path from "node:path";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = "captures_replacement";

function exercise(api) {
  const initial = api.apply(10);
  const plusThree = api.replace(3);
  const first = api.apply(10);
  api.replace(-2);
  return [initial, first, api.apply(10), plusThree(10), api.original(10)];
}

test("replacement updates the live dispatcher but preserves earlier function values", async () => {
  const { entry, importOutput, verdict } = runSpec(fixture);
  assert.ok(verdict.moves.length > 0);
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(exercise(api), [10, 13, 8, 13, 10]);
  }
});

test("moving the function binding without its writer would assign to an import", () => {
  const { verdict } = runSpec(fixture, { config: "separated.yaml", expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/i);
});

const startup = { ecmascript: true, flags: ["--renames=off"] };
for (const [file, snapshot, calls, answer] of [
  ["constant.mjs", 0, 0, 42],
  ["capture.mjs", 3, 3, 3],
  ["extra.mjs", 3, 3, 42],
  ["identity.mjs", 3, 3, 21],
  ["argument.mjs", 0, 0, 42],
  ["read.mjs", 3, 3, 45],
  ["write.mjs", 0, 1, 42],
  ["entry.mjs", 0, 1, 42],
]) {
  for (const config of ["config.yaml", "safe.yaml"]) {
    test(`startup call in ${file} preserves the counter and snapshot with ${config}`, async () => {
      const { entry, ast, importOutput, verdict } = runSpec("captures_startup", { ...startup, entry: file, config });
      // Both orders yield the same exports. Check which one was actually emitted.
      if (file === "write.mjs") {
        const requests = (module) =>
          ast(module)
            .body.filter((s) => s.source)
            .map((s) => s.source.value);
        const order =
          config === "safe.yaml" ? ["cell", "snapshot", "result", "marker"] : ["cell", "snapshot", "marker", "result"];
        assert.deepEqual(
          requests(file),
          order.map((owner) => "./main/" + owner + ".mjs")
        );
        for (const owner of ["cell", "marker"]) assert.deepEqual(requests("main/" + owner + ".mjs"), []);
        for (const owner of ["snapshot", "result"])
          assert.deepEqual(requests("main/" + owner + ".mjs"), ["./cell.mjs"]);
      }
      assert.ok(verdict.moves.length > 0);
      for (const api of [await import(entry), await importOutput()]) {
        assert.deepEqual({ ...api }, { snapshot, calls, marker: 1, answer });
      }
    });
  }
}

test("advancing a read-only call before its snapshot preserves both live values", async () => {
  const { entry, importOutput } = runSpec("captures_startup", {
    ...startup,
    entry: "capture.mjs",
    config: "unsafe.yaml",
  });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { snapshot: 3, calls: 3, marker: 1, answer: 3 });
  }
});

const indirect = ["getter.mjs", "callback.mjs", "coercion.mjs"];
for (const entry of indirect) {
  const reason = entry === "coercion.mjs" ? "an object is converted to a primitive" : undefined;
  for (const config of ["config.yaml", "safe.yaml"]) {
    const preview =
      config === "safe.yaml" && entry !== "callback.mjs"
        ? { level: "up-to-stop", reason }
        : reason && { level: "all-outcomes", reason };
    test(`${entry}: ${preview ? "preview" : "certify"} the ${config} split with one indirect write`, async () => {
      const result = runSpec("captures_startup", { ...startup, entry, config, preview });
      for (const api of [await import(result.entry), await result.importOutput()]) {
        assert.deepEqual({ ...api }, { snapshot: 0, calls: 1, marker: 1, answer: 42 });
      }
      if (config === "config.yaml") {
        // Load the writer before the entry in a fresh realm to witness the refused order.
        const early = observeModule(path.join(result.out, entry), path.join(result.out, "main/result.mjs"));
        assert.deepEqual(early.exports, { snapshot: 1, calls: 1, marker: 1, answer: 42 });
      }
    });
  }
}

for (const entry of ["write.mjs", "entry.mjs", ...indirect]) {
  test(`advancing the call in ${entry} before the snapshot would change the snapshot to 1`, () => {
    const { verdict } = runSpec("captures_startup", { ...startup, entry, config: "unsafe.yaml", expected: 1 });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}

test("a callback replaces Object.defineProperty before the capture", () => {
  const { entry, out } = runSpec("captures_intrinsic", {
    ...startup,
    preview: { level: "all-outcomes", reason: "an object is written to a property of host value %Object%" },
  });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file).exports, { result: 7, same: true });
  }
  const early = observeModule(path.join(out, "entry.mjs"), path.join(out, "main/capture.mjs"));
  assert.deepEqual(early.exports, { result: {}, same: false });
});

test("capturing Object.defineProperty before the callback would save the native method", () => {
  const { verdict } = runSpec("captures_intrinsic", { ...startup, config: "early.yaml", expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

function afterHost(source, config = source, { expected = 0, equivalence = "all-outcomes", flags = [] } = {}) {
  const modules = {
    entry: ["start", "box", "label"],
    call: ["start", "twice", "label"],
    write: ["start", "counter", "bumped"],
    shared: ["box", "borrower", "label"],
    early: ["label", "start", "box"],
    exposed: ["label", "box"],
    assumed: ["angle", "start"],
    order: ["lookup"],
    computed: ["box", "next", "start"],
    computed_exposed: ["box", "next", "borrower"],
    update: ["start", "label"],
    update_early: ["start", "counter", "after"],
    second: ["box", "start", "again", "label"],
    second_shared: ["box", "start", "again_borrower", "label"],
  }[config].map((name) => name + ".yaml");
  return runSpec("captures_after_host", {
    equivalence,
    flags,
    entry: source + ".mjs",
    config: config === "entry" ? "config.yaml" : config + ".yaml",
    modules,
    expected,
  });
}

function refusedAfterHost(source, config) {
  const { verdict } = afterHost(source, config, { expected: 1 });
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
}

for (const [source, picked] of [
  ["entry", 1],
  ["call", 42],
]) {
  test(`a constant advances past a local ${source === "call" ? "call" : "read"} after an opaque host call`, async () => {
    const { entry, importOutput } = afterHost(source);
    const token = {};
    globalThis.host = () => token;
    try {
      for (const api of [await import(entry), await importOutput(source + ".mjs")]) {
        assert.deepEqual({ ...api }, { start: token, picked, label: "ready" });
        assert.equal(api.start, token);
      }
    } finally {
      delete globalThis.host;
    }
  });
}

test("a constant advances past an update and typeof after a host call", async () => {
  const { entry, importOutput } = afterHost("update");
  const token = {};
  globalThis.host = () => token;
  try {
    for (const api of [await import(entry), await importOutput("update.mjs")]) {
      assert.deepEqual({ ...api }, { start: token, previous: 1, kind: "function", after: 2, label: "ready" });
    }
  } finally {
    delete globalThis.host;
  }
});

test("a read cannot advance past an update of the binding", () => {
  refusedAfterHost("update", "update_early");
});

test("a constant advances past a read that neither of two host calls can affect", async () => {
  const { entry, importOutput } = afterHost("second");
  const token = {};
  globalThis.host = () => token;
  try {
    for (const api of [await import(entry), await importOutput("second.mjs")]) {
      assert.deepEqual({ ...api }, { start: token, again: token, picked: 1, label: "ready" });
    }
  } finally {
    delete globalThis.host;
  }
});

test("a call cannot advance past a read of the binding it writes after a host call", () => {
  refusedAfterHost("write", "write");
});

for (const [name, source, config] of [
  ["a read of an object the host received", "shared", "shared"],
  ["a read of an object the second of two host calls received", "second_shared", "second_shared"],
  ["the host call itself", "entry", "early"],
]) {
  test(`a constant advances past ${name} when a failure leaves nobody to read it`, async () => {
    const { entry, importOutput } = afterHost(source, config, { equivalence: "up-to-stop" });
    const failure = new Error("host");
    globalThis.host = () => {
      throw failure;
    };
    try {
      for (const load of [() => import(entry + "?throws"), () => importOutput(source + ".mjs")]) {
        await assert.rejects(load, (error) => error === failure);
      }
    } finally {
      delete globalThis.host;
    }
  });
}

test("arithmetic on a local property advances past a host call", async () => {
  const { importOutput } = afterHost("computed", "computed", { equivalence: "up-to-stop" });
  globalThis.host = () => 5;
  try {
    assert.deepEqual({ ...(await importOutput("computed.mjs")) }, { start: 5, next: 2 });
  } finally {
    delete globalThis.host;
  }
});

test("arithmetic cannot advance past a host call that received its operand", () => {
  refusedAfterHost("computed_exposed", "computed_exposed");
});

test("a built-in read advances past a host call only under a named assumption", async () => {
  // Without the assumption, `Math.PI` could be a getter that observes the call.
  refusedAfterHost("assumed", "assumed");
  const { verdict, importOutput } = afterHost("assumed", "assumed", {
    equivalence: "up-to-stop",
    flags: ["--host-promise", "ecmascript"],
  });
  assert.deepEqual(
    verdict.hostPromises.filter((row) => !row.impliedBy).map((row) => row.id),
    ["ecmascript"]
  );
  globalThis.host = () => 5;
  try {
    assert.deepEqual({ ...(await importOutput("assumed.mjs")) }, { start: 5, angle: Math.PI / 12 });
  } finally {
    delete globalThis.host;
  }
});

test("a refusal names the reordered built-in reads, not a unit in between", () => {
  const { verdict } = afterHost("order", "order", { expected: 1 });
  // Unit 3, the local call, sits next to `new Map()` but could move past it.
  assert.deepEqual(
    verdict.refusal.scheduleFailure.namedUnits.map((unit) => unit.id),
    [0, 4]
  );
});

test("a constant cannot advance past a host call that received its reader", () => {
  refusedAfterHost("exposed", "exposed");
});

const assuming = ["--host-promise", "ecmascript"];

test("a counter advances past local calls that read promised built-ins", async () => {
  const modules = ["counter.yaml", "reads.yaml"];
  const { entry, importOutput, verdict } = runSpec("captures_promised_reads", {
    equivalence: "all-outcomes",
    flags: assuming,
    modules,
  });
  assert.ok(verdict.hostPromises.some((row) => row.id === "ecmascript"));
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { angle: Math.PI / 2, least: Math.min, first: 1, calls: 1 });
  }
});

test("without the promise, a counter advances past local calls only up to a stop", async () => {
  const { entry, importOutput } = runSpec("captures_promised_reads", {
    equivalence: "up-to-stop",
    modules: ["counter.yaml", "reads.yaml"],
  });
  const failure = new Error("min");
  const min = Object.getOwnPropertyDescriptor(Math, "min");
  Object.defineProperty(Math, "min", {
    configurable: true,
    get() {
      throw failure;
    },
  });
  try {
    for (const load of [() => import(entry + "?throws"), () => importOutput()]) {
      await assert.rejects(load, (error) => error === failure);
    }
  } finally {
    Object.defineProperty(Math, "min", min);
  }
});

for (const source of ["direct", "alias", "computed", "called", "callback"]) {
  test(`a promised read of Math.min cannot pass its replacement in ${source}.mjs`, () => {
    const suffix = source === "alias" ? "_alias" : "";
    const { verdict } = runSpec("captures_promised_reads", {
      equivalence: "all-outcomes",
      flags: assuming,
      entry: source + ".mjs",
      config: `early${suffix}.yaml`,
      modules: ["choice.yaml", `replacement${suffix}.yaml`],
      expected: 1,
    });
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  });
}

function aheadOfHost(source, options) {
  const suffix = source === "registered" ? "_registered" : "";
  return runSpec("captures_ahead_of_host", {
    equivalence: "up-to-stop",
    entry: source + ".mjs",
    config: suffix ? "registered.yaml" : "config.yaml",
    modules: ["state", "first", "start"].map((name) => name + suffix + ".yaml"),
    ...options,
  });
}

test("a call that updates private state advances past a host call", async () => {
  const { entry, importOutput } = aheadOfHost("entry");
  const failure = new Error("host");
  try {
    globalThis.host = () => {
      throw failure;
    };
    for (const load of [() => import(entry + "?throws"), () => importOutput()]) {
      await assert.rejects(load, (error) => error === failure);
    }
    globalThis.host = () => 5;
    // The failed output import cached its rejected modules, so check a fresh copy.
    const again = aheadOfHost("entry");
    for (const { start, first } of [await import(again.entry), await again.importOutput()]) {
      assert.deepEqual({ start, first }, { start: 5, first: { id: 1 } });
    }
  } finally {
    delete globalThis.host;
  }
});

for (const [source, reason] of [
  ["alias", "the host receives the object it writes"],
  ["chain", "the host reaches the object through another object"],
  ["closure", "the host receives a closure over the object"],
  ["registered", "an earlier host call received a closure over the object"],
  ["reader", "the host may run a function that reads the binding it writes"],
  ["writer", "the host may run a function that writes the binding it reads"],
  ["result", "the host may read its result"],
  ["throws", "it throws"],
]) {
  test(`a call cannot advance past a host call when ${reason}`, () => {
    const { verdict } = aheadOfHost(source, { expected: 1 });
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  });
}

test("a built-in read cannot advance past a host call that may replace it", () => {
  for (const flags of [[], assuming]) {
    const { verdict } = aheadOfHost("builtin", { expected: 1, flags });
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  }
});

test("a counter advances past local calls of intrinsics that a promise identifies", async () => {
  const modules = ["counter.yaml", "calls.yaml"];
  const { entry, importOutput, verdict } = runSpec("captures_promised_calls", {
    equivalence: "all-outcomes",
    flags: assuming,
    modules,
  });
  assert.ok(verdict.hostPromises.some((row) => row.id === "ecmascript"));
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { kind: Symbol.for("node"), settings: { size: 1 }, list: true, first: 1, calls: 1 });
    assert.ok(Object.isSealed(api.settings));
  }
  // Without the promise, `Symbol.for` may be a getter that throws and shows how far the counter got.
  runSpec("captures_promised_calls", { equivalence: "up-to-stop", modules });
});

test("a counter advances past local calls that construct promised intrinsics", async () => {
  const layout = {
    entry: "constructed.mjs",
    config: "constructed.yaml",
    modules: ["counter.yaml", "instances.yaml"],
  };
  const { entry, importOutput } = runSpec("captures_promised_calls", {
    ...layout,
    equivalence: "all-outcomes",
    flags: assuming,
  });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { cache: new Map(), words: /a+/g, first: 1, calls: 1 });
  }
  runSpec("captures_promised_calls", { ...layout, equivalence: "up-to-stop" });
});

for (const [source, config, modules] of [
  ["replaced", "early", ["choice.yaml", "replacement.yaml"]],
  ["grown", "early_lock", ["lock.yaml", "growth.yaml"]],
  ["replaced_constructor", "early_instance", ["instance.yaml", "constructor.yaml"]],
]) {
  test(`a promised call cannot pass the write that it depends on in ${source}.mjs`, () => {
    const { verdict } = runSpec("captures_promised_calls", {
      equivalence: "all-outcomes",
      flags: assuming,
      entry: source + ".mjs",
      config: config + ".yaml",
      modules,
      expected: 1,
    });
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  });
}
