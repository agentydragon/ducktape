import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { movedLeaf, certifyMove, refuseStagedSchedule, stageMove, strictRefusal } from "../../check_move.mjs";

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
  const { entry, operation, out } = stageMove(source, [0, 1], movedLeaf);
  certifyMove(entry, operation, out);
  const setter = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(setter, 'Object.defineProperty(Object.prototype, "tail", { set() { throw new RangeError(); } });');
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file, setter), { output: "", exports: { fresh: true } });
  }

  const reused = stageMove(source.replace("second = pair()", "second = first"), [0, 1], movedLeaf);
  assert.equal(strictRefusal([reused.entry, reused.operation, reused.out]).reference.end, "threw");
  assert.deepEqual(observeModule(reused.entry), { output: "", error: "BrokenLink" });
});

const definitions = [0, 1, 2, 3];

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

test("moving the wrapper or splitting both phases keeps the live lookup after the getter", () => {
  const { entry, operation, out } = stageMove(program(), definitions, movedLeaf);
  certifyMove(entry, operation, out);
  const phases = [
    { target: "factory.mjs", units: definitions, importOrder: [] },
    { target: "prepare.mjs", units: [4], importOrder: ["factory.mjs"] },
    { target: "call.mjs", units: [5], importOrder: ["prepare.mjs", "factory.mjs"] },
  ];
  writeFileSync(
    operation,
    JSON.stringify([
      {
        op: "phases",
        source: "entry.mjs",
        phases,
        imports: { "entry.mjs": ["call.mjs", "factory.mjs", "prepare.mjs"] },
      },
    ])
  );
  const split = path.join(path.dirname(entry), "split");
  certifyMove(entry, operation, split);
  const expected = { output: "", exports: { distinct: true, shared: true, result: 2 } };
  const emitted = path.join(split, "entry.mjs");
  for (const file of [entry, path.join(out, "entry.mjs"), emitted]) {
    assert.deepEqual(observeModule(file), expected);
  }
  // The call phase needs the getter's effect even though it imports no value from it.
  assert.deepEqual(observeModule(emitted, path.join(split, "call.mjs")), expected);
});

test("advancing the call across the getter observes the old method", () => {
  const { entry, operation, out } = stageMove(program(), [...definitions, 5], movedLeaf);
  const refused = refuseStagedSchedule([entry, operation, out], "structural_initializer_may_throw_ahead");
  const { movedUnits, crossedUnits } = refused.refusal.scheduleFailure;
  assert.deepEqual(
    movedUnits.map((unit) => unit.id),
    [5]
  );
  assert.deepEqual(
    crossedUnits.map((unit) => unit.id),
    [4]
  );
  const early = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(early, program({ early: true }));
  assert.deepEqual(observeModule(early), { output: "", exports: { distinct: true, shared: true, result: 1 } });
});

test("the getter and factory compete to throw first", () => {
  for (const [early, error] of [
    [false, "GetterFailure"],
    [true, "FactoryFailure"],
  ]) {
    const { entry, operation, out } = stageMove(program({ early, throwing: true }), definitions, movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.equal(verdict.reference.end, "threw");
    assert.equal(verdict.reference.ordinal, 4);
    assert.deepEqual(observeModule(entry), { output: "", error });
  }
});
