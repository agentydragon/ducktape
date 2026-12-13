import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const root = path.join(process.env.TEST_TMPDIR, "retained-reply-emitted");
execFileSync(process.env.GRAPH_RETAINED_REPLY_EMITTER, [root], { stdio: "inherit" });
const model = JSON.parse(readFileSync(path.join(root, "observations.json"), "utf8"));

function collectModules(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const fullPath = path.join(directory, entry.name);
    return entry.isDirectory() ? collectModules(fullPath) : [fullPath];
  });
}

function corruptRecordedArgument(directory) {
  const candidates = collectModules(directory).filter((file) => file.endsWith(".mjs"));
  const changed = candidates.filter((file) => {
    const source = readFileSync(file, "utf8");
    if (!source.includes("record(argument)")) return false;
    writeFileSync(file, source.replace("record(argument)", "record(false)"));
    return true;
  });
  assert.equal(changed.length, 1, "negative control finds the single emitted record(argument) call");
}

async function observe(tree, throwMiddle, corrupt = false) {
  const directory = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reply-realm-"));
  const source = path.join(root, tree);
  cpSync(source, directory, { recursive: true });
  if (corrupt) corruptRecordedArgument(directory);
  const history = [];
  globalThis.record = (value) => {
    history.push(`argument:${value}`);
  };
  globalThis.first = (callback) => {
    history.push("first");
    try {
      callback(true);
    } catch (error) {
      assert.equal(error.name, "ReferenceError");
      history.push("first-callback-threw");
    }
    return true;
  };
  globalThis.middle = (callback) => {
    history.push("middle");
    try {
      callback(true);
    } catch (error) {
      assert.equal(error.name, "ReferenceError");
      history.push("middle-callback-threw");
      if (throwMiddle) throw "middle failed";
    }
    return true;
  };
  globalThis.last = (value) => {
    history.push(`last:${value}`);
    return value;
  };
  let namespace;
  let error;
  try {
    namespace = await import(pathToFileURL(path.join(directory, "entry.mjs")).href);
  } catch (caught) {
    error = caught;
  } finally {
    delete globalThis.record;
    delete globalThis.first;
    delete globalThis.middle;
    delete globalThis.last;
    rmSync(directory, { recursive: true, force: true });
  }
  if (throwMiddle) {
    assert.equal(error, "middle failed");
  } else if (error) {
    throw error;
  }
  return { history, namespace, error };
}

function exportedValues(namespace) {
  return {
    firstState: namespace.firstState,
    argument: namespace.argument,
    lastResult: namespace.lastResult,
    finalArgument: namespace.finalArgument,
  };
}

test("printed finite-reply graph matches checked source observations", async () => {
  // Force graph planning on this import-free input. The CLI cannot supply
  // the test's callback world; use its real readback gate, then run in Node.
  const log = path.join(root, "moves.json");
  const batch = (target, units) => ({ op: "batch", moves: [{ source: "entry.mjs", target, units }] });
  writeFileSync(log, JSON.stringify([batch("callback.mjs", [0, 1]), batch("saved.mjs", [2])]));
  const verdict = JSON.parse(
    execFileSync(
      process.env.OPERATIONS,
      ["--placement-only", path.join(root, "original", "entry.mjs"), log, path.join(root, "published")],
      { encoding: "utf8" }
    )
  );
  assert.equal(verdict.guarantee, "all-outcomes");
  for (const tree of ["original", "emitted", "published"]) {
    const normal = await observe(tree, false);
    assert.deepEqual(normal.history, model.normalHistory, `${tree}: normal request history`);
    assert.deepEqual(exportedValues(normal.namespace), model.normalExports, `${tree}: normal exports`);

    const throwing = await observe(tree, true);
    assert.deepEqual(throwing.history, model.throwHistory, `${tree}: throwing request history`);
    assert.equal(model.throwArgumentMutation, true);
    assert.ok(throwing.history.includes("argument:true"), `${tree}: mutation before the throw`);
    assert.equal(model.throwLastResultInitialized, false);
    assert.equal(model.throwReachedLastRequest, false);
    assert.ok(!throwing.history.some((event) => event.startsWith("last:")), `${tree}: skipped suffix call`);
  }

  const negative = await observe("emitted", false, true);
  const expectedNegativeHistory = [...model.normalHistory];
  expectedNegativeHistory[3] = "argument:false";
  assert.deepEqual(
    negative.history,
    expectedNegativeHistory,
    "negative control changes the observed reply history at record"
  );
  assert.deepEqual(
    exportedValues(negative.namespace),
    model.normalExports,
    "negative control preserves the final values"
  );
  assert.notDeepEqual(negative.history, model.normalHistory, "ordered history comparison rejects the negative control");
});
