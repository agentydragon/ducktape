import assert from "node:assert/strict";
import { cpSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const root = path.join(process.env.TEST_TMPDIR, "retained-reply-evidence");
execFileSync(process.env.REPLY_PREFIX_EVIDENCE, [root], { stdio: "inherit" });
const model = JSON.parse(readFileSync(path.join(root, "observations.json"), "utf8"));

function openHostExports(namespace) {
  return {
    firstState: namespace.firstState,
    argument: namespace.argument,
    lastResult: namespace.lastResult,
    finalArgument: namespace.finalArgument,
  };
}

async function observeOpenHost(throwMiddle) {
  const directory = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reply-open-host-"));
  cpSync(path.join(root, "original"), directory, { recursive: true });
  const history = [];
  globalThis.record = (value) => history.push(`argument:${value}`);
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
  return { history, namespace, error };
}

async function observeCertified(entryPath) {
  const namespace = await import(pathToFileURL(entryPath).href);
  const interaction = await import(pathToFileURL(path.join(path.dirname(entryPath), "interaction.mjs")).href);
  return {
    exports: { finalValue: namespace.finalValue, afterValue: namespace.afterValue },
    history: interaction.history,
    value: interaction.value,
  };
}

test("strict publication refuses open host replies before creating output", async () => {
  const log = path.join(root, "open-host-moves.json");
  const output = path.join(root, "open-host-published");
  const batch = (target, units, requests) => ({
    op: "batch",
    moves: [{ source: "entry.mjs", target, units, importOrder: [] }],
    imports: { "entry.mjs": requests },
  });
  writeFileSync(
    log,
    JSON.stringify([
      batch("callback.mjs", [0, 1], ["callback.mjs"]),
      batch("saved.mjs", [2], ["callback.mjs", "saved.mjs"]),
    ])
  );
  const strict = spawnSync(process.env.OPERATIONS, [path.join(root, "original", "entry.mjs"), log, output], {
    encoding: "utf8",
  });
  assert.ifError(strict.error);
  assert.equal(strict.status, 1, strict.stdout + strict.stderr);
  const refusal = JSON.parse(strict.stdout);
  assert.equal(refusal.status, "rejected");
  assert.equal(refusal.mode, "certified-startup");
  assert.equal(refusal.guarantee, "all-outcomes");
  assert.equal(refusal.reason, "reference startup stopped at schedule position 2: unsupported host reference first");
  assert.deepEqual(refusal.reference.unansweredHostRef, { kind: "binding", name: "first" });
  assert.equal(refusal.certificateStartup, undefined);
  assert.equal(existsSync(output), false, "a refused strict run publishes no output directory");

  const normal = await observeOpenHost(false);
  assert.deepEqual(normal.history, model.normalHistory);
  assert.deepEqual(openHostExports(normal.namespace), model.normalExports);

  const throwing = await observeOpenHost(true);
  assert.equal(throwing.error, "middle failed");
  assert.deepEqual(throwing.history, model.throwHistory);
  assert.equal(model.throwArgumentMutation, true);
  assert.equal(model.throwLastResultInitialized, false);
  assert.equal(model.throwReachedLastRequest, false);
  assert.ok(throwing.history.includes("argument:true"), "the callback mutation precedes the throw");
  assert.ok(!throwing.history.some((event) => event.startsWith("last:")), "the throw skips the last request");
});

test("a local interaction publishes strictly and preserves ordered replies", async () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "reply_prefix_certified");
  const entry = path.join(fixture, "entry.mjs");
  const moves = path.join(fixture, "moves.json");
  const output = path.join(root, "certified-published");
  const publication = spawnSync(process.env.OPERATIONS, [entry, moves, output], { encoding: "utf8" });
  assert.ifError(publication.error);
  assert.equal(publication.status, 0, publication.stdout + publication.stderr);
  const verdict = JSON.parse(publication.stdout);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, {
    end: "normal",
    world: "reference",
    candidateCertifiedNormal: true,
  });
  assert.deepEqual(verdict.modules.toSorted(), ["callback.mjs", "entry.mjs", "interaction.mjs"]);
  for (const file of ["entry.mjs", "callback.mjs", "interaction.mjs"]) {
    assert.equal(existsSync(path.join(output, file)), true, `published ${file}`);
  }

  const original = await observeCertified(entry);
  const published = await observeCertified(path.join(output, "entry.mjs"));
  const expected = {
    exports: { finalValue: true, afterValue: true },
    history: "first|writer|first-return|",
    value: true,
  };
  assert.deepEqual(original, expected, "the local implementation records the modeled reply order and mutation");
  assert.deepEqual(published, expected, "the strict installed output preserves the same reply and state");

  const mutantDirectory = mkdtempSync(path.join(root, "reply-observation-mutant-"));
  cpSync(output, mutantDirectory, { recursive: true });
  const callbackPath = path.join(mutantDirectory, "callback.mjs");
  const callbackSource = readFileSync(callbackPath, "utf8");
  assert.ok(callbackSource.includes('record("writer")'));
  writeFileSync(callbackPath, callbackSource.replace('record("writer")', 'record("writer-changed")'));
  const mutant = await observeCertified(path.join(mutantDirectory, "entry.mjs"));
  rmSync(mutantDirectory, { recursive: true, force: true });
  assert.deepEqual(mutant.exports, published.exports, "the negative control preserves final exports");
  assert.equal(mutant.value, published.value);
  assert.equal(mutant.history, "first|writer-changed|first-return|");
  assert.notEqual(mutant.history, published.history, "ordered interaction comparison detects the mutation");
});
