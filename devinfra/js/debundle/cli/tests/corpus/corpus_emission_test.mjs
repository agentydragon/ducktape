import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("Proxy construction preserves argument effects and defers handler lookup", async () => {
  const { entry, importOutput } = runSpec("emission_proxy", { ecmascript: true });
  const source = await import(entry);
  const emitted = await importOutput();
  const proxyModule = await importOutput("main/proxy.mjs");

  for (const api of [source, emitted]) {
    assert.equal(api.constructed, "target-key,handler-key");
    assert.notEqual(api.proxy, api.target);
    assert.equal(api.read(), 3);
    assert.equal(api.events(), "target-key,handler-key,lookup:get,trap:value");
  }
  assert.equal(emitted.proxy, proxyModule.proxy);
});

for (const placement of ["local", "residual", "sibling"]) {
  test(`returned object properties keep their binding through ${placement} placement`, async () => {
    const { entry, importOutput } = runSpec("emission_return_object", { config: `${placement}.yaml` });
    const source = await import(entry);
    const emitted = await importOutput();

    const owner = { local: "result", residual: "residual", sibling: "provider" }[placement];
    assert.equal((await importOutput(`main/${owner}.mjs`)).label, emitted.label);
    assert.equal((await importOutput("main/result.mjs")).makeResult, emitted.makeResult);
    for (const api of [source, emitted]) {
      const first = api.makeResult();
      const second = api.makeResult();
      assert.deepEqual(Object.keys(first), ["label"]);
      assert.equal(first.label, "foo");
      assert.equal(first.label, api.readLabel());
      assert.notEqual(first, second);
    }
  });
}

test("a claimed function keeps its import of node:path", async () => {
  const { entry, importOutput } = runSpec("emission_node_builtin", {
    equivalence: true,
    flags: ["--host-module", "node:path"],
    chunks: ["node_path=node:path"],
  });
  for (const api of [await import(entry), await importOutput()]) {
    assert.equal(api.readBase(), "example");
    assert.equal(api.pathBase("/tmp/sample"), "sample");
  }
});

test("a requested default name is not a legal local binding", async () => {
  // TODO: keep a legal local with a separate default export alias.
  const { verdict } = runSpec("emission_reserved_import", { flags: ["--renames=on"], expected: 1 });
  assert.match(verdict.reason, /`default` is not a valid binding name/);
  const { entry, importOutput } = runSpec("emission_reserved_import", { flags: ["--renames=off"] });
  const source = await import(entry);
  const emitted = await importOutput();
  const owner = await importOutput("main/implementation.mjs");

  assert.equal(source.getImplementation().value, "impl-value");
  assert.equal(emitted.getImplementation(), owner.implementation);
  assert.equal(owner.implementation.value, "impl-value");
});

test("a use-site match keeps the decorator helper with its selected class layout", async () => {
  const { entry, importOutput } = runSpec("emission_use_site");
  const source = await import(entry);
  const emitted = await importOutput();
  const model = await importOutput("main/model.mjs");
  const helper = await importOutput("main/decorate_helper.mjs");

  assert.equal(emitted.Greeting, model.Greeting);
  assert.equal(typeof helper.decorateMember, "function");
  for (const api of [source, emitted]) {
    assert.equal(new api.Greeting().greet(), "hi!");
  }
});

test("per_atomic_group remains a strict refusal until its ownership model is supported", async () => {
  // The legacy corpus accepts this leading-import layout. Keep that success as
  // a TODO until selector resolution can prove the generated atomic groups.
  const { entry, verdict } = runSpec("emission_per_atomic_group", {
    entry: "write.mjs",
    chunks: ["baseline=baseline.mjs"],
    ecmascript: true,
    expected: 1,
  });
  const source = await import(entry);

  assert.equal(source.result, 41);
  assert.match(verdict.reason, /per_atomic_group/);
});

// An accepted split alone does not show that a rename ran. Observe the
// chosen spelling in the report and in the generated module.
for (const [entry, result] of [
  ["safe.mjs", "undefined"],
  ["parameter.mjs", "B"],
]) {
  test(`the shadowing local in ${entry} permits the outer rename`, async () => {
    const {
      entry: original,
      importOutput,
      verdict,
    } = runSpec("emission_rename_capture", {
      entry,
      config: "safe.yaml",
      flags: ["--renames=on"],
    });
    assert.deepEqual(
      verdict.renames.map(({ binding, to }) => [binding, to]),
      [["source_value", "taken_name"]]
    );
    assert.equal((await importOutput("main/value.mjs")).taken_name, "A");
    for (const api of [await import(original), await importOutput()]) {
      assert.equal(api.source_value, "A");
      assert.equal(api.read("B"), result);
    }
  });
}

test("a reference to the outer binding would be captured by the parameter", async () => {
  const { entry, verdict } = runSpec("emission_rename_capture", {
    entry: "capture.mjs",
    config: "safe.yaml",
    flags: ["--renames=on"],
    expected: 1,
  });
  assert.equal((await import(entry)).read("B"), "AB");
  assert.match(verdict.reason, /`taken_name` already names/);
});

test("a rename cannot capture a sibling binding", async () => {
  const { entry, verdict } = runSpec("emission_rename_capture", {
    entry: "collision.mjs",
    config: "collision.yaml",
    flags: ["--renames=on"],
    expected: 1,
  });
  const source = await import(entry);

  assert.deepEqual([source.origin_name, source.sibling_name], ["A", "R"]);
  assert.match(verdict.reason, /`sibling_name` already names/);
});

test("returned object properties preserve provider, residual, and global values", async () => {
  const { entry, importOutput } = runSpec("emission_extra_return_object", {
    chunks: ["provider=provider.mjs"],
  });
  const source = await import(entry);
  const emitted = await importOutput();
  const result = await importOutput("main/result.mjs");
  const values = await importOutput("provider/values.mjs");

  assert.equal(result.makeRecord, emitted.makeRecord);
  assert.equal(result.readLabel, emitted.readLabel);
  assert.equal(values.label, emitted.readLabel());
  for (const api of [source, emitted]) {
    const first = api.makeRecord();
    assert.deepEqual(Object.keys(first), ["label", "suffix", "logger"]);
    assert.equal(first.label, "from provider");
    assert.equal(first.suffix, "tail");
    assert.equal(first.logger, console);
    assert.equal(first.label, api.readLabel());
    assert.notEqual(first, api.makeRecord());
  }
});

test("module renames leave shadowed bindings and label names in their scopes", async () => {
  const { entry, importOutput, ast, verdict } = runSpec("emission_extra_rename_scope", {
    flags: ["--renames=on"],
  });
  const source = await import(entry);
  const emitted = await importOutput();
  const renamed = await importOutput("main/value.mjs");

  assert.deepEqual(
    verdict.renames.map(({ binding, to }) => [binding, to]),
    [["source_value", "taken_name"]]
  );
  assert.equal(renamed.taken_name, "outer");
  assert.equal(renamed.labeledValue, emitted.labeledValue);
  for (const api of [source, emitted]) {
    assert.equal(api.source_value, "outer");
    assert.equal(api.localValue(), "inner");
    assert.equal(api.labeledValue(), "outer");
  }

  const body = ast("main/value.mjs").body;
  const localValue = body.find(
    (statement) => statement.type === "FunctionDeclaration" && statement.id.name === "localValue"
  );
  assert.equal(localValue.body.body[0].declarations[0].id.name, "source_value");
  assert.equal(localValue.body.body[1].argument.name, "source_value");
  const labeledValue = body.find(
    (statement) => statement.type === "FunctionDeclaration" && statement.id.name === "labeledValue"
  );
  const label = labeledValue.body.body[0];
  assert.equal(label.label.name, "source_value");
  assert.equal(label.body.body.body[0].label.name, "source_value");
  assert.equal(labeledValue.body.body[1].argument.name, "taken_name");
});

test("shorthand keys are preserved by a move but block an unsafe rename", async () => {
  // TODO: expand both shorthands into explicit keys when renaming.
  const { verdict } = runSpec("emission_extra_rename_shorthand", { flags: ["--renames=on"], expected: 1 });
  assert.match(verdict.reason, /`source_value` appears in a shorthand property, whose key would change/);
  const { entry, importOutput } = runSpec("emission_extra_rename_shorthand", { flags: ["--renames=off"] });
  const source = await import(entry);
  const emitted = await importOutput();
  const valueModule = await importOutput("main/value.mjs");
  assert.equal(valueModule.source_value, "A");
  assert.equal(valueModule.readRecord, emitted.readRecord);
  for (const api of [source, emitted]) {
    assert.equal(api.source_value, "A");
    const record = api.readRecord({ source_value: "B" });
    assert.deepEqual(Object.keys(record), ["source_value", "received"]);
    assert.deepEqual(record, { source_value: "A", received: "B" });
  }
});

test("an entry export alias cannot replace the private binding read by a moved function", async () => {
  // The inline layout would expose the private binding as an extra entry export.
  const { verdict } = runSpec("emission_return_object", { entry: "alias.mjs", config: "inline.yaml", expected: 1 });
  assert.match(verdict.reason, /entry exports resolve to different linked cells; extra 1:/);
  const { entry, importOutput } = runSpec("emission_return_object", { entry: "alias.mjs", config: "residual.yaml" });
  const emitted = await importOutput();
  const result = await importOutput("main/result.mjs");
  assert.equal(result.makeResult, emitted.makeResult);
  assert.equal(result.readLabel, emitted.readLabel);
  for (const api of [await import(entry), emitted]) {
    assert.deepEqual(Object.keys(api), ["label", "makeResult", "readLabel"]);
    assert.equal(api.label, "public");
    assert.equal(api.readLabel(), "foo");
    assert.deepEqual(api.makeResult(), { label: "foo" });
  }
});

test("moving object spread preserves property copying and field order", async () => {
  const { entry, importOutput } = runSpec("emission_object_spread", { flags: ["--renames=off"] });
  const { api: emitted } = await importOutput();
  const moved = await importOutput("main/copy.mjs");
  assert.equal(emitted.copyThenOverride, moved.copyThenOverride);
  assert.equal(emitted.overrideThenCopy, moved.overrideThenCopy);
  for (const { copyThenOverride, overrideThenCopy } of [(await import(entry)).api, emitted]) {
    const order = [];
    const hidden = Symbol("hidden");
    const symbol = Symbol("copied");
    const prototype = {
      set __proto__(_) {
        assert.fail("used the inherited setter");
      },
      inherited: true,
    };
    const value = {
      __proto__: prototype,
      get later() {
        order.push("later");
        return "later";
      },
      get 3() {
        order.push("index");
        delete this.later;
        this.newKey = true;
        return this.marker;
      },
      marker: "receiver",
      error: "original",
      get [symbol]() {
        order.push("symbol");
        return this.marker;
      },
    };
    Object.defineProperty(value, hidden, { enumerable: false, value: "hidden" });
    Object.defineProperty(value, "__proto__", { enumerable: true, value: "own", configurable: true });
    const copy = copyThenOverride(value);
    assert.deepEqual(order, ["index", "symbol"]);
    assert.deepEqual(Reflect.ownKeys(copy), ["3", "marker", "error", "__proto__", symbol]);
    assert.equal(Object.getPrototypeOf(copy), Object.prototype);
    for (const key of ["3", "marker", "__proto__", symbol]) {
      assert.deepEqual(Object.getOwnPropertyDescriptor(copy, key), {
        value: key === "__proto__" ? "own" : "receiver",
        writable: true,
        enumerable: true,
        configurable: true,
      });
    }
    assert.equal(copy.error(), "original");
    value.error = "changed";
    assert.equal(copy.error(), "changed");

    const thrown = {};
    const abrupt = {
      get before() {
        order.push("before");
        return 1;
      },
      get stop() {
        order.push("stop");
        throw thrown;
      },
      get after() {
        order.push("after");
        return 3;
      },
    };
    assert.throws(
      () => copyThenOverride(abrupt),
      (error) => error === thrown
    );
    assert.deepEqual(order, ["index", "symbol", "before", "stop"]);
    assert.equal(overrideThenCopy({ error: "original" }).error, "original");
  }
});

test("renaming the moved copy function would change the public shorthand key", () => {
  const { verdict } = runSpec("emission_object_spread", { flags: ["--renames=on"], expected: 1 });
  assert.match(verdict.reason, /`copyThenOverride` appears in a shorthand property, whose key would change/);
});
