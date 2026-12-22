import assert from "node:assert/strict";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { checkField, program, reenter, split, writeProvider } from "../../field_fixture.mjs";

writeProvider();
const set = 'field(Bounds, "boundsCache", new WeakMap());';
const alias = "var Alias = Bounds;";

// Mutating the class through its inner name preserves the outer binding.
// Replacing that binding in the callback or the value argument breaks the alias.
const callback = reenter("update", "target.update();");
for (const mode of ["alias", "alias-callback", "alias-tail"]) {
  const update = mode === "alias-callback" ? "Bounds = class Replacement {}" : "Local.updated = true";
  const header = `var Bounds = class Local { static update() { ${update} } };`;
  const call =
    mode === "alias-tail" ? 'field(Bounds, "boundsCache", (Bounds = class Replacement {}, new WeakMap()));' : set;
  const same = 'console.log("same", Alias === Bounds, "updated", Alias.updated === true);';
  const entry = program(header, call, alias, same);
  checkField(mode);
  const original = { output: `same true updated ${mode === "alias"}\n`, exports: {} };
  assert.deepEqual(observeModule(entry, callback), original);
  const candidate = split(mode, [1, 3], mode === "alias" ? 0 : 1);
  if (mode === "alias") {
    assert.deepEqual(observeModule(candidate.emitted, callback), original);
  } else if (mode === "alias-callback") {
    const failure = candidate.verdict.refusal.scheduleFailure;
    assert.equal(failure.obligationCode, "structural_moved_region_access");
    assert.equal(failure.regionWitness.subject.binding.name, "Bounds");
    assert.equal(failure.regionWitness.accessingUnit, 2);
  } else {
    assert.match(candidate.verdict.reason, /assignment to imported binding Bounds/);
  }
  program(header, alias, call, same);
  assert.deepEqual(observeModule(entry, callback), {
    output: `same ${mode === "alias"} updated ${mode !== "alias-callback"}\n`,
    exports: {},
  });
}

// The method captures only replace. Its earlier closure retains the outer
// binding, so moving Alias before the call saves the wrong class.
const replace = "var replace = () => { Bounds = class Replacement {}; };";
const indirect = "var Bounds = class Local { static update() { replace(); } };";
const report = "console.log(Alias === Bounds);";
const entry = program(replace, indirect, set, alias, report);
checkField("alias-callback");
assert.deepEqual(observeModule(entry, callback), { output: "true\n", exports: {} });
const refused = split("alias-prefix", [1, 2, 4], 1);
assert.equal(refused.verdict.refusal.scheduleFailure.obligationCode, "structural_moved_region_access");
program(replace, indirect, alias, set, report);
assert.deepEqual(observeModule(entry, callback), { output: "false\n", exports: {} });
