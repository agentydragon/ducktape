import assert from "node:assert/strict";
import { copyFileSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { strictRefusal, certifyStartup } from "../../check_move.mjs";
import { runSpec } from "../../cli_fixture.mjs";
import { sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "named_exports");
const source = path.join(fixture, "entry.mjs");

test("both public aliases keep the moved helper across successive extractions", () => {
  const { out, verdict } = runSpec("named_exports");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/base.mjs", "main/helper.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const program = parseModule(entry).body;
  const bindings = program
    .filter((s) => s.type === "ImportDeclaration")
    .flatMap((s) => s.specifiers.map((spec) => [spec.local.name, s.source.value]));
  assert.deepEqual(Object.fromEntries(bindings), { factor: "./main/base.mjs", helper: "./main/helper.mjs" });
  const consumer = path.join(fixture, "consumer.mjs");
  const splitConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, splitConsumer);
  const observed = observeModule(consumer);
  assert.deepEqual(observed, {
    output: "",
    exports: { names: ["anotherName", "factor", "kept", "publicHelper"], result: [true, 42, 12, 6, 9] },
  });
  assert.deepEqual(observeModule(splitConsumer), observed);
});

test("an absent public export selector is refused before publication", () => {
  const spec = stageSpec(readFileSync(source, "utf8"), [{ export: "absent" }], { owner: "worker" });
  const verdict = strictRefusal(specArgs(spec));
  assert.match(verdict.reason, /selector|export/i);
});

test("a trailing export list preserves the existing literal-only commuting move", () => {
  const spec = stageSpec(
    "const first = 1; const next = 2; export { first };",
    [sourceMatch("const next = 2;", ["next"])],
    {
      owner: "worker",
    }
  );
  certifyStartup(specArgs(spec));
  assert.deepEqual(observeModule(path.join(spec.out, "entry.mjs")), { output: "", exports: { first: 1 } });
});

const defaults = path.join(import.meta.dirname, "../../fixtures", "default_expression");

test("the default snapshots the value between two named exports", () => {
  const { out, entry, verdict } = runSpec("default_expression");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/first.mjs"]);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { current: 2, default: 1, first: 1 } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("the default expression stays in its original module", () => {
  const entry = path.join(defaults, "entry.mjs");
  const spec = stageSpec(readFileSync(entry, "utf8"), [sourceMatch("export default current;")], { owner: "worker" });
  const verdict = strictRefusal(specArgs(spec));
  assert.match(verdict.reason, /default export|selector|claim/i);
});
