import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";

import { runSpec } from "../../cli_fixture.mjs";

test("sibling arrows can reuse a local spelling after an expression hole", async () => {
  const { importOutput, verdict } = runSpec("syntax_functions");
  assert.deepEqual(verdict.moves[0].units, [0, 1, 2, 3, 4, 5]);
  const api = await importOutput();
  assert.deepEqual(api.format([{ label: " left " }, { label: " " }, { label: "right" }]), ["LEFT", "RIGHT"]);
  assert.deepEqual(
    api.collect((...xs) => xs, 5),
    [1, 2, "marker", 3, 4, 5]
  );
  assert.deepEqual(api.scale(4), [0, 5, 8, 10]);
  assert.equal(api.read({ value: 3, ignored: "four" }), 7);
  assert.equal(api.choose(2, 3), 9);
  assert.equal(api.clamp(-5), 5);
});

function observeRegistry(file) {
  const script = `
    const { run, registered } = await import(process.argv[1]);
    process.stdout.write(JSON.stringify([run.name, run(), registered]));
  `;
  return JSON.parse(
    execFileSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
      encoding: "utf8",
    })
  );
}

for (const equivalence of [true, false]) {
  test(`the verdict identifies the registry lookup's spelling basis (equivalence only: ${equivalence})`, () => {
    const original = ["handler", 7, true];
    const before = runSpec("syntax_registry", { equivalence });
    assert.deepEqual(observeRegistry(before.entry), original);
    assert.deepEqual(observeRegistry(path.join(before.out, "entry.mjs")), original);
    assert.equal(before.verdict.comparisonBasis, "original_binding_spellings");
    assert.equal(before.verdict.warnings?.some((w) => w.kind === "renamed_bindings") ?? false, false);

    const { out, verdict } = runSpec("syntax_registry", { equivalence, flags: ["--renames=on"] });
    assert.deepEqual(observeRegistry(path.join(out, "entry.mjs")), ["printed", 7, false]);
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.presentation, "common_display");
    assert.equal(verdict.comparisonBasis, "input_with_output_spellings");
    assert.match(verdict.warnings.find((w) => w.kind === "renamed_bindings").reason, /\.name/);
    assert.equal(verdict.certificateStartup?.candidateCertifiedNormal, equivalence ? undefined : true);
  });
}

for (const renames of ["on", "off"]) {
  test(`grouped matches select only the requested split declarators (renames ${renames})`, async () => {
    const { importOutput, verdict } = runSpec("syntax_packed", { flags: [`--renames=${renames}`] });
    const [move] = verdict.moves;
    assert.deepEqual(move.units, [1, 2, 4, 7]);
    assert.deepEqual(move.members, {
      1: { a: "left" },
      2: { b: "right" },
      4: { pair: "combine" },
      7: { size: "last" },
    });
    const api = await importOutput();
    assert.equal(api.pair.name, renames === "on" ? "combine" : "pair");
    assert.equal(api.pair(), "Token-left-42:Token-right-53");
    assert.deepEqual([api.start, api.end, api.unused, api.code, api.size], [1, 9, 8, "stable", 10]);
  });
}

test("member gaps preserve later parameter references and an arrow's object body", async () => {
  const { importOutput, verdict } = runSpec("syntax_members");
  assert.deepEqual(verdict.moves[0].units, [0, 1]);
  const { Counter, widget } = await importOutput();
  const counter = new Counter();
  counter.setup();
  counter.open();
  counter.tick();
  assert.equal(counter.close(4), 10);
  counter.reset();
  assert.equal(counter.value, 0);
  const view = widget({ title: "Hello" });
  assert.deepEqual([view.kind, view.debug, view.render()], ["widget", true, "Hello"]);
});

test("a commented export range claims both regex anchors but skips the intervening declaration", async () => {
  const { importOutput, verdict } = runSpec("syntax_ranges");
  assert.deepEqual(
    verdict.moves.map(({ owner, units }) => [owner, units]),
    [
      ["anchors", [0, 2]],
      ["styles", [3, 4]],
    ]
  );
  const { middle, styles } = await importOutput();
  assert.equal(middle(), "untouched");
  assert.deepEqual(styles, { first: "Style-top-A4", second: "Style-end-Z6" });
});

test("statement, switch and sequence runs preserve literal anchors and evaluation order", async () => {
  const { importOutput, verdict } = runSpec("syntax_statements");
  assert.deepEqual(verdict.moves[0].units, [0, 1, 2, 4, 5]);
  const { route, pipeline, other, decorate, visit } = await importOutput();
  assert.deepEqual(["alpha", "go", "unknown"].map(route), [1, 42, 0]);
  const log = [];
  const record = (value) => log.push(value);
  assert.equal(pipeline(record), 2);
  assert.equal(other(record), 4);
  visit(record);
  assert.deepEqual(log, ["left", "right", "first", "last", "a", "pinned", "b", "end", "c"]);
  const target = {};
  assert.equal(
    decorate(target, (value) => {
      value.seen = true;
    }),
    target
  );
  assert.equal(target.seen, true);
});

test("an explicit literal key cannot be a property-list wildcard", () => {
  const { verdict } = runSpec("syntax_members", { config: "invalid.yaml", expected: 1 });
  assert.match(verdict.reason, /selector hole ANYTHING is not supported in literal identifier position/);
});

test("a nested call pins one action and its property distinguishes the ambiguous pair", async () => {
  const { importOutput } = runSpec("syntax_calls");
  const { start, stop } = await importOutput();
  const api = { tools: { open: (n) => n + 1, close: (n) => n - 1 } };
  assert.equal(start(api), 2);
  assert.equal(stop(api), 0);

  const { verdict } = runSpec("syntax_calls", { config: "ambiguous.yaml", expected: 1 });
  const [{ outcome }] = verdict.selectorFailure.outcomes;
  assert.equal(outcome.kind, "ambiguous");
  assert.deepEqual(
    outcome.differentiators.map(({ anchor }) => anchor),
    [
      { kind: "member_property", value: "open" },
      { kind: "member_property", value: "close" },
    ]
  );
});
