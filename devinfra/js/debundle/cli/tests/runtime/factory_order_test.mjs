import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { binding, sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

test("each factory call allocates both ends of a link and keeps the captured owner", () => {
  const source = `
    const owner = {};
    function pair() {
      const head = { owner, tail: null };
      head.tail = { head };
      return head;
    }
    const first = pair();
    const second = pair();
    export const fresh = first !== second && first.tail !== second.tail;
    if (!fresh || first.tail.head !== first || second.tail.head !== second ||
        first.owner !== owner || second.owner !== owner) throw { name: "BrokenLink" };`;
  const spec = stageSpec(source, [binding("owner"), binding("pair")]);
  const { entry, out } = spec;
  certifyStartup(specArgs(spec));
  const setter = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(setter, 'Object.defineProperty(Object.prototype, "tail", { set() { throw new RangeError(); } });');
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file, setter), { output: "", exports: { fresh: true } });
  }

  const reused = stageSpec(source.replace("second = pair()", "second = first"), [binding("owner"), binding("pair")]);
  assert.equal(strictRefusal(specArgs(reused)).reference.end, "threw");
  assert.deepEqual(observeModule(reused.entry), { output: "", error: "BrokenLink" });
});

const definitions = [binding("state"), binding("reader"), binding("writer"), binding("build")];

function program({ early = false, throwing = false } = {}) {
  const prepare = "writer.install;";
  const call = "const result = build();";
  return `
    const state = { make() { ${throwing ? 'throw { name: "FactoryFailure" };' : "return 1;"} } };
    const reader = { state };
    const writer = {
      state,
      get install() {
        ${throwing ? 'throw { name: "GetterFailure" };' : "this.state.make = () => 2;"}
      }
    };
    function build() { return reader.state.make(); }
    ${early ? call + prepare : prepare + call}
    export const distinct = reader !== writer;
    export const shared = reader.state === writer.state;
    export { result };`;
}

test("moving the wrapper or splitting getter and call owners keeps the live lookup order", () => {
  const source = program();
  const spec = stageSpec(source, definitions);
  const { entry, out } = spec;
  certifyStartup(specArgs(spec));
  const split = stageSpec(source, [], {
    owners: {
      factory: definitions,
      prepare: [sourceMatch("writer.install;")],
      call: [binding("result")],
    },
    ownerImportsByName: {
      prepare: [{ module: "factory" }],
      call: [{ module: "prepare" }, { module: "factory" }],
    },
  });
  certifyStartup(specArgs(split));
  const expected = { output: "", exports: { distinct: true, shared: true, result: 2 } };
  const emitted = path.join(split.out, "entry.mjs");
  for (const file of [entry, path.join(out, "entry.mjs"), emitted]) {
    assert.deepEqual(observeModule(file), expected);
  }
  // The call phase needs the getter's effect even though it imports no value from it.
  assert.deepEqual(observeModule(emitted, path.join(split.out, "main", "call.mjs")), expected);
});

test("advancing the call across the getter observes the old method", () => {
  const spec = stageSpec(program(), [...definitions, binding("result")]);
  const refused = strictRefusal(specArgs(spec));
  assert.ok(refused.refusal.scheduleFailure, refused.reason);
  const early = path.join(path.dirname(spec.entry), "early.mjs");
  writeFileSync(early, program({ early: true }));
  assert.deepEqual(observeModule(early), { output: "", exports: { distinct: true, shared: true, result: 1 } });
});

test("the getter and factory compete to throw first", () => {
  for (const [early, error] of [
    [false, "GetterFailure"],
    [true, "FactoryFailure"],
  ]) {
    const spec = stageSpec(program({ early, throwing: true }), definitions);
    const verdict = strictRefusal(specArgs(spec));
    assert.equal(verdict.reference.end, "threw");
    assert.deepEqual(observeModule(spec.entry), { output: "", error });
  }
});
