import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { seededRandom } from "../../../testing/seeded_random.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

// No ambient observations. Node loads independent files as a consumer, including
// calls after startup that the CLI's synchronous certificate does not cover.
const deployment = { version: 1, profile: "standalone_ecmascript" };
const config = path.join(process.env.TEST_TMPDIR, "ordinary.json");
writeFileSync(config, JSON.stringify(deployment));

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
        controlLines: [
          reader,
          save,
          "function sample() { try { return saved(); } catch (error) { return error; } }",
          cell,
          "function adjust(amount) { current += amount; return current; }",
          "const seen = sample();",
          "export { current, current as mirror, read, saved, seen, adjust };",
        ],
        moveSelectors: ["read", "saved", "sample", "seen"].map((name) => binding(name)),
        earlySelectors: ["read", "saved", "sample", "current", "adjust"].map((name) => binding(name)),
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
          controlLines: [
            cell,
            reader,
            save,
            "function adjust(n, fail) { try { current += n; if (fail) throw { written: current, read }; return current; } finally { current += fee; } }",
            "function attempt(n) { try { return adjust(n, true); } catch (error) { return error.read() - error.written; } }",
            `const fee = ${cleanup};`,
            "const seen = saved();",
            `const amount = ${delta};`,
            `const reply = ${call};`,
            "export { current, current as mirror, read, saved, seen, adjust, reply };",
          ],
          moveSelectors: ["current", "read", "saved", "adjust", "attempt", "fee"].map((name) => binding(name)),
          earlySelectors: ["current", "read", "saved", "adjust", "attempt", "fee", "seen"].map((name) => binding(name)),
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
  const { lines, cycle } = example;
  const source = control ? example.controlLines : lines;
  const selectors = control ? example.earlySelectors : example.moveSelectors;
  const spec = stageSpec(source.join("\n"), selectors, {
    owner: "moved",
    ownerImports: cycle && !control ? [{ chunk: "main" }] : [],
  });
  const { entry, out } = spec;
  const verdict = certifyStartup(specArgs(spec, ["--deployment", config]));
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
  const seen = control ? example.earlySeen : example.seen;
  await checkConsumer(entry, example, seen);
  const api = await checkConsumer(path.join(out, "entry.mjs"), example, seen);
  const provider = await import(pathToFileURL(path.join(out, "main/moved.mjs")));
  assert.equal(provider.read, api.read);
  counts[control ? "certifiedControls" : "certified"]++;
}

function refuseEarly({ lines, earlySelectors }) {
  const spec = stageSpec(lines.join("\n"), earlySelectors, { owner: "moved" });
  const verdict = strictRefusal(specArgs(spec, ["--deployment", config]));
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(verdict.refusal.scheduleFailure.binding, "seen");
  counts.scheduleRefusals++;
}

async function refuseThrow({ lines, moveSelectors, reply, live }) {
  const spec = stageSpec(lines.join("\n"), moveSelectors, { owner: "moved" });
  const { entry } = spec;
  const verdict = strictRefusal(specArgs(spec, ["--deployment", config]));
  assert.equal(verdict.guarantee, "all_outcomes");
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
    async function check(text, initialized) {
      const selectors = initialized
        ? [binding("makeWriter"), binding("saved"), binding("current")]
        : [binding("makeWriter"), binding("saved"), binding("attempt"), binding("early"), binding("current")];
      const spec = stageSpec(text, selectors, { owner: "moved" });
      const { entry, out } = spec;
      const verdict = certifyStartup(specArgs(spec, ["--deployment", config]));
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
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

    await check(source, false);
    // Advancing only the initializer past the call suppresses the let TDZ
    // or prevents the var initializer from overwriting the early write.
    const spec = stageSpec(source, [binding("makeWriter"), binding("saved"), binding("current")], { owner: "moved" });
    const refused = strictRefusal(specArgs(spec, ["--deployment", config]));
    assert.ok(refused.refusal?.scheduleFailure, refused.reason);
    await check([...writer, cell, ...call, ...entryBody].join("\n"), true);
  });
}
