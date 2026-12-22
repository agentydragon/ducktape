import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { seededRandom } from "../../../seeded_random.mjs";
import { movedLeaf, certify, stageMove, strictRefusal } from "../../check_move.mjs";

// No ambient observations. Node loads independent files as a consumer, including
// calls after startup that the CLI's synchronous certificate does not cover.
const deployment = { version: 1, profile: "standalone-ecmascript" };
const config = path.join(process.env.TEST_TMPDIR, "ordinary.json");
writeFileSync(config, JSON.stringify(deployment));
const flags = ["--deployment", config];

const readers = {
  hoisted: "function read() { return current; }",
  lexical: "const read = () => current;",
  // The two occurrences in the body and argument resolve to different cells.
  shadowed: "const read = (current => () => current())(() => current);",
};

function* programs(seed) {
  const rng = seededRandom(seed);
  for (const [capture, reader] of Object.entries(readers)) {
    for (const kind of ["let", "var"]) {
      const initial = 20 + rng.int(30);
      // The write and cleanup must never cancel and hide a stale snapshot.
      const delta = (6 + rng.int(8)) * rng.pick([-1, 1]);
      const fee = 1 + rng.int(5);
      const cell = `${kind} current = ${initial};`;
      const save = rng.pick([
        "const saved = read;",
        "const saved = (fn => fn)(read);",
        "const saved = ({ read }).read;",
      ]);
      const label = `${capture} / ${kind}`;
      // In the split the moved reader imports current back from the entry.
      // Calling it before the declaration distinguishes TDZ from undefined.
      yield {
        label: `${label} / initialization`,
        lines: [
          reader,
          save,
          "function sample() { try { return saved(); } catch (error) { return error; } }",
          "const seen = sample();",
          cell,
          "function adjust(amount) { current += amount; return current; }",
          "export { current, current as mirror, read, saved, seen, adjust };",
        ],
        move: [0, 1, 2, 3],
        early: [0, 1, 2, 4, 5],
        cycle: true,
        live: initial,
        seen: kind === "let" ? "ReferenceError" : undefined,
        earlySeen: initial,
        delta,
        fee: 0,
      };

      // Moving fee over an independent literal is safe. Taking seen along
      // would also move the read across the call and its finally write.
      // Opposite finally writes leave the same thrown snapshot but change
      // the value reachable from the closure carried by the exception.
      for (const [exit, cleanup] of [
        ["return", fee],
        ["catch", fee],
        ["throw", fee],
        ["throw", -fee],
      ]) {
        const call = exit === "catch" ? "attempt(amount)" : `adjust(amount, ${exit === "throw"})`;
        yield {
          label: `${label} / ${exit} / cleanup ${cleanup}`,
          lines: [
            cell,
            reader,
            save,
            "function adjust(n, fail) { try { current += n; if (fail) throw { written: current, read }; return current; } finally { current += fee; } }",
            "function attempt(n) { try { return adjust(n, true); } catch (error) { return error.read() - error.written; } }",
            `const amount = ${delta};`,
            `const fee = ${cleanup};`,
            `const reply = ${call};`,
            "const seen = saved();",
            "export { current, current as mirror, read, saved, seen, adjust, reply };",
          ],
          move: [0, 1, 2, 3, 4, 6],
          early: [0, 1, 2, 3, 4, 6, 8],
          throws: exit === "throw",
          reply: exit === "catch" ? cleanup : initial + delta,
          live: initial + delta + cleanup,
          seen: initial + delta + cleanup,
          earlySeen: initial,
          delta,
          fee: cleanup,
        };
      }
    }
  }
}

const counts = { certified: 0, certifiedControls: 0, scheduleRefusals: 0, startupThrows: 0 };

async function checkConsumer(file, example, expectedSeen) {
  const api = await import(pathToFileURL(file));
  const { live, delta, fee, reply } = example;
  const names = ["adjust", "current", "mirror", "read", "saved", "seen"];
  if (!example.cycle) names.push("reply");
  assert.deepEqual(Object.keys(api), names.toSorted());
  assert.equal(api.saved, api.read);
  if (expectedSeen === "ReferenceError") assert.ok(api.seen instanceof ReferenceError);
  else assert.equal(api.seen, expectedSeen);
  assert.equal(api.reply, reply);
  const check = (expected) => {
    assert.deepEqual([api.current, api.mirror, api.read(), api.saved()], Array(4).fill(expected));
  };
  check(live);
  assert.equal(api.adjust(delta, false), live + delta);
  const after = live + delta + fee;
  check(after);
  if (!example.cycle) {
    assert.throws(
      () => api.adjust(delta, true),
      (error) => {
        assert.equal(error.written, after + delta);
        assert.equal(error.read, api.saved);
        return true;
      }
    );
    check(after + delta + fee);
  }
  return api;
}

async function publish(example, control = false) {
  const { lines, move, early, cycle } = example;
  // A rejection publishes nothing. Materialize that schedule independently
  // by making its evaluation order the *input* of a second checked split.
  const source = control ? [...early.map((i) => lines[i]), ...lines.filter((_, i) => !early.includes(i))] : lines;
  const units = control ? early.map((_, i) => i) : move;
  const { entry, operation, out } = stageMove(source.join("\n"), units, movedLeaf);
  if (cycle && !control) {
    writeFileSync(
      operation,
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "moved.mjs",
          units,
          importOrder: ["entry.mjs"],
          imports: { "entry.mjs": ["moved.mjs"] },
        },
      ])
    );
  }
  const verdict = certify(entry, operation, out, flags);
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  const seen = control ? example.earlySeen : example.seen;
  await checkConsumer(entry, example, seen);
  const api = await checkConsumer(path.join(out, "entry.mjs"), example, seen);
  const provider = await import(pathToFileURL(path.join(out, "moved.mjs")));
  assert.equal(provider.read, api.read);
  counts[control ? "certifiedControls" : "certified"]++;
}

function refuseEarly({ lines, early, cycle }) {
  const { entry, operation, out } = stageMove(lines.join("\n"), early, movedLeaf);
  const verdict = strictRefusal([...flags, entry, operation, out]);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  const { movedUnits, crossedUnits, regionWitness, obligationCode } = verdict.refusal.scheduleFailure;
  const [pivot, crossed] = cycle ? [4, 3] : [8, 7];
  assert.ok(movedUnits.some((u) => u.id === pivot && u.candidate.module === "moved.mjs"));
  assert.ok(crossedUnits.some((u) => u.id === crossed && u.candidate.module === "entry.mjs"));
  if (cycle) {
    assert.equal(regionWitness.cause.kind, "linked-state");
    assert.ok(regionWitness.subject.bindings.some((b) => b.name === "current"));
  } else assert.equal(obligationCode, "structural_initializer_may_throw_ahead");
  counts.scheduleRefusals++;
}

async function refuseThrow({ lines, move, reply, live }) {
  const { entry, operation, out } = stageMove(lines.join("\n"), move, movedLeaf);
  const verdict = strictRefusal([...flags, entry, operation, out]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.reference.ordinal, 7);
  await assert.rejects(import(pathToFileURL(entry)), (error) => {
    assert.equal(error.written, reply);
    assert.equal(error.read(), live);
    return true;
  });
  counts.startupThrows++;
}

const seed = 20261215;
test(`ordinary ECMAScript split matrix, seed ${seed}`, async (t) => {
  for (const example of programs(seed)) {
    await t.test(example.label, async () => {
      if (example.throws) return refuseThrow(example);
      await publish(example);
      refuseEarly(example);
      assert.notEqual(example.seen, example.earlySeen);
      await publish(example, true);
    });
  }
  t.diagnostic(JSON.stringify({ seed, ...counts }));
  assert.deepEqual(counts, { certified: 18, certifiedControls: 18, scheduleRefusals: 18, startupThrows: 12 });
});

for (const kind of ["let", "var"]) {
  test(`saved writer before ${kind} initialization and after the split`, async () => {
    const writer = ["function makeWriter() { return next => current = next; }", "const saved = makeWriter();"];
    const call = [
      "function attempt() { try { return saved(7); } catch (error) { return error; } }",
      "const early = attempt();",
    ];
    const cell = `${kind} current = 2;`;
    const entryBody = ["const read = () => current;", "export { current, current as mirror, saved, early, read };"];
    const source = [...writer, ...call, cell, ...entryBody].join("\n");

    // Both safe splits move the writer with its cell. The reader stays in the entry.
    async function check(text, units, initialized) {
      const { entry, operation, out } = stageMove(text, units, movedLeaf);
      const verdict = certify(entry, operation, out, flags);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
      for (const file of [entry, path.join(out, "entry.mjs")]) {
        const api = await import(pathToFileURL(file));
        if (!initialized && kind === "let") assert.ok(api.early instanceof ReferenceError);
        else assert.equal(api.early, 7);
        const values = () => [api.current, api.mirror, api.read()];
        assert.deepEqual(values(), initialized ? [7, 7, 7] : [2, 2, 2]);
        assert.equal(api.saved(11), 11);
        assert.deepEqual(values(), [11, 11, 11]);
      }
    }

    await check(source, [0, 1, 2, 3, 4], false);
    // Advancing only the initializer past the call suppresses the let TDZ
    // or prevents the var initializer from overwriting the early write.
    const { entry, operation, out } = stageMove(source, [0, 1, 4], movedLeaf);
    const refused = strictRefusal([...flags, entry, operation, out]);
    assert.ok(refused.refusal?.scheduleFailure, refused.reason);
    await check([...writer, cell, ...call, ...entryBody].join("\n"), [0, 1, 2], true);
  });
}
