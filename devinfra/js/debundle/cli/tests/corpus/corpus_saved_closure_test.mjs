import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

import { runSpec } from "../../cli_fixture.mjs";

function observeInFreshNode(entry, client) {
  const child = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `const api = await import(process.argv[1]); console.log(JSON.stringify(await (${client})(api)));`,
      pathToFileURL(entry).href,
    ],
    { encoding: "utf8" }
  );
  assert.equal(child.status, 0, child.stderr);
  return JSON.parse(child.stdout);
}

function containsAliasWrite(node) {
  if (!node || typeof node !== "object") return false;
  if (
    node.type === "AssignmentExpression" &&
    node.left.type === "MemberExpression" &&
    node.left.property.type === "Identifier" &&
    node.left.property.name === "value"
  ) {
    return true;
  }
  return Object.values(node).some((value) =>
    Array.isArray(value) ? value.some(containsAliasWrite) : containsAliasWrite(value)
  );
}

test("an accepted saved closure split preserves alias writes, throws, and queued reads", () => {
  const { entry, out, ast, verdict } = runSpec("saved_closure", { equivalence: "all_outcomes" });
  assert.equal(verdict.status, "accepted");
  assert.ok(containsAliasWrite(ast("main/scenario.mjs")), "the split must move the writer body");

  const exercise = (api) => api.exercise();
  const original = observeInFreshNode(entry, exercise);
  const emitted = observeInFreshNode(`${out}/entry.mjs`, exercise);
  const expected = {
    aliasIsCell: true,
    savedIsWriter: true,
    beforeIsOriginal: true,
    currentIsWritten: true,
    readIsWritten: true,
    currentValue: "after",
    readValue: "after",
    caughtStop: true,
    events: ["call", "write", "throw:expected", "read"],
  };
  assert.deepEqual(original, expected);
  assert.deepEqual(emitted, original);
});

test("a queued callback reads the live export when its turn arrives", () => {
  const { entry, out, verdict } = runSpec("captures_replacement", { equivalence: "all_outcomes" });
  assert.equal(verdict.status, "accepted");
  assert.ok(verdict.moves.length > 0);

  async function readAfterReplacement(api) {
    const saved = api.transform;
    const pending = new Promise((resolve) => queueMicrotask(() => resolve(api.transform)));
    const replacement = api.replace(3);
    // The read runs first. Resolving pending puts the await continuation
    // behind this second write, so it can see three distinct closures.
    queueMicrotask(() => api.replace(5));
    const observed = await pending;
    return {
      observedIsReplacement: observed === replacement,
      savedIsOriginal: saved === api.original,
      observedValue: observed(10),
      savedValue: saved(10),
      liveValue: api.transform(10),
    };
  }

  const original = observeInFreshNode(entry, readAfterReplacement);
  const emitted = observeInFreshNode(`${out}/entry.mjs`, readAfterReplacement);
  assert.deepEqual(original, {
    observedIsReplacement: true,
    savedIsOriginal: true,
    observedValue: 13,
    savedValue: 10,
    liveValue: 15,
  });
  assert.deepEqual(emitted, original);
});

test("moved writers update only the intended live export, even on throw", () => {
  const { entry, out, verdict } = runSpec("captures_writers", {
    equivalence: "all_outcomes",
    flags: ["--renames=on"],
  });
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.renames.map(({ to }) => to).sort(), ["first", "second"]);

  function exercise(api) {
    const snapshot = () => [api.left, api.right, ...api.read()];
    const put = api.make(3);
    const other = api.make(10);
    const local = api.shadow(4);
    const reason = {};
    const before = snapshot();
    put(5);
    const afterWrite = snapshot();
    const first = local(2);
    let caught;
    try {
      api.fail(13, reason);
    } catch (error) {
      caught = error;
    }
    const afterThrow = snapshot();
    other(7);
    const second = local(3);
    return { before, afterWrite, afterThrow, afterReuse: snapshot(), first, second, sameReason: caught === reason };
  }

  const original = observeInFreshNode(entry, exercise);
  assert.deepEqual(original, {
    before: [0, 0, 0, 0],
    afterWrite: [8, 0, 8, 0],
    afterThrow: [8, 13, 8, 13],
    afterReuse: [17, 13, 17, 13],
    first: 6,
    second: 9,
    sameReason: true,
  });
  assert.deepEqual(observeInFreshNode(`${out}/entry.mjs`, exercise), original);
});
