import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const entry = path.join(process.env.TEST_TMPDIR, "input.mjs");
const out = path.join(process.env.TEST_TMPDIR, "out");
mkdirSync(out);
const source = `let flag = false;
let spare = false;
function commit() { flag = true; }
export { flag as selected, spare as backup, commit };`;
writeFileSync(entry, source);
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [entry, out], { stdio: "inherit" });

const load = (file) => import(pathToFileURL(file).href);
const cellsSource = readFileSync(path.join(out, "cells.mjs"), "utf8");
assert.match(cellsSource, /let changed = false/);
assert.match(cellsSource, /function commit\(\) \{ changed = true; \}/);
for (const mod of [await load(entry), await load(path.join(out, "entry.mjs"))]) {
  assert.deepEqual(Object.keys(mod), ["backup", "commit", "selected"]);
  assert.equal(mod.commit.name, "commit");
  assert.equal(mod.selected, false);
  assert.equal(mod.backup, false);
  assert.equal(mod.commit(), undefined);
  assert.equal(mod.selected, true);
  assert.equal(mod.backup, false);
}

// A different cell starts out indistinguishable but misses the callback's write.
const rebound = path.join(out, "rebound.mjs");
writeFileSync(rebound, source.replace("flag as selected", "spare as selected"));
const wrong = await load(rebound);
assert.equal(wrong.selected, false);
wrong.commit();
assert.equal(wrong.selected, false);

// The host catches the callback's reason and can immediately see the write.
const abrupt = path.join(process.env.TEST_TMPDIR, "abrupt.mjs");
const thrownOut = path.join(process.env.TEST_TMPDIR, "throw");
mkdirSync(thrownOut);
writeFileSync(abrupt, source.replace("flag = true;", 'flag = true; throw "written";'));
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [abrupt, thrownOut, "throw"], { stdio: "inherit" });
for (const mod of [await load(abrupt), await load(path.join(thrownOut, "entry.mjs"))]) {
  const saved = mod.commit;
  assert.equal(mod.selected, false);
  assert.throws(
    () => saved(),
    (reason) => reason === "written"
  );
  assert.equal(saved.name, "commit");
  assert.equal(mod.selected, true);
  assert.equal(mod.backup, false);
}

// Deliver the registered closure synchronously while late is uninitialized.
const early = path.join(process.env.TEST_TMPDIR, "early.mjs");
const earlyOut = path.join(process.env.TEST_TMPDIR, "early");
mkdirSync(earlyOut);
const earlySource = source.replace("flag = true; }", "flag = true; return late; } register(commit); let late = false;");
writeFileSync(early, earlySource);
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [early, earlyOut, "tdz"], { stdio: "inherit" });

async function observe(file) {
  let saved;
  let result;
  globalThis.register = (fn) => {
    assert.equal(saved, undefined);
    saved = fn;
    try {
      result = fn();
    } catch (e) {
      assert.ok(e instanceof ReferenceError);
      result = e.message;
    }
  };
  try {
    const mod = await load(file);
    assert.equal(saved, mod.commit);
    assert.equal(saved.name, "commit");
    assert.equal(mod.selected, true);
    assert.equal(mod.backup, false);
    assert.equal(saved(), false);
    return result;
  } finally {
    delete globalThis.register;
  }
}

const message = await observe(early);
assert.match(message, /late/);
assert.equal(await observe(path.join(earlyOut, "entry.mjs")), message);
const swapped = path.join(process.env.TEST_TMPDIR, "swapped.mjs");
writeFileSync(
  swapped,
  earlySource.replace("register(commit); let late = false;", "let late = false; register(commit);")
);
assert.equal(await observe(swapped), false);

// Snapshot the first write before a second call can overwrite it.
const two = path.join(process.env.TEST_TMPDIR, "two.mjs");
const twoOut = path.join(process.env.TEST_TMPDIR, "two");
mkdirSync(twoOut);
const twoSource = `let flag = false;
let spare = false;
function commit() { flag = true; return late; }
function other() { flag = true; return late; }
register(commit);
let late = flag;
export { flag as selected, flag as alias, spare as backup, commit, commit as again, other };`;
writeFileSync(two, twoSource);
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [two, twoOut, "two"], { stdio: "inherit" });
assert.match(readFileSync(path.join(twoOut, "cells.mjs"), "utf8"), /let late = changed/);

async function deliverTwice(file, expected, callback) {
  let saved;
  globalThis.register = (fn) => {
    assert.equal(saved, undefined);
    saved = fn;
    assert.throws(() => fn(), { name: "ReferenceError", message });
  };
  try {
    const mod = await load(file);
    assert.equal(saved, mod[callback]);
    assert.equal(saved.name, callback);
    assert.equal(mod.again, mod.commit);
    assert.notEqual(mod.other, mod.commit);
    assert.equal(mod.selected, true);
    assert.equal(mod.alias, true);
    assert.equal(mod.backup, false);
    assert.equal(saved(), expected);
    assert.equal(mod.selected, true);
    assert.equal(mod.backup, false);
  } finally {
    delete globalThis.register;
  }
}

await deliverTwice(two, true, "commit");
await deliverTwice(path.join(twoOut, "entry.mjs"), true, "commit");
const redirected = path.join(process.env.TEST_TMPDIR, "redirected.mjs");
writeFileSync(redirected, twoSource.replace("let late = flag", "let late = spare"));
await deliverTwice(redirected, false, "commit");
const other = path.join(process.env.TEST_TMPDIR, "other.mjs");
writeFileSync(other, twoSource.replace("register(commit)", "register(other)"));
await deliverTwice(other, true, "other");

// The checker derives the registration, callback, and snapshot from the
// transformed graph. Run the actual CLI on the same move and rename.
for (const [binding, to, first] of [
  ["flag", "published", true],
  ["active", "enabled", false],
]) {
  const root = path.join(process.env.TEST_TMPDIR, to);
  const input = path.join(root, "entry.mjs");
  const checked = path.join(root, "checked");
  const output = path.join(root, "output");
  const ops = path.join(root, "operations.json");
  mkdirSync(checked, { recursive: true });
  const text = `let ${binding} = ${!first};
let spare = ${!first};
function update(incoming) { ${binding} = incoming; return snapshot; }
subscribe(update);
let snapshot = ${binding};
export { ${binding} as current, spare, update as send };`;
  writeFileSync(input, text);
  execFileSync(process.env.DISPLAY_MOVE_RUNNER, [input, checked, "derived", binding, to], { stdio: "inherit" });
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "cells.mjs",
        units: [0, 1, 2, 3, 4],
        importOrder: [],
        imports: { "entry.mjs": ["cells.mjs"] },
      },
      { op: "rename", module: "cells.mjs", binding, to },
    ])
  );
  // Without an explicit registration the reference world must still stop here.
  const startup = spawnSync(process.env.OPERATIONS, [input, ops, path.join(root, "startup")], { encoding: "utf8" });
  assert.equal(startup.status, 1);
  const stopped = JSON.parse(startup.stdout);
  assert.equal(stopped.reference.unansweredHostRef.name, "subscribe");
  assert.equal(stopped.certificateStartup, undefined);
  assert.equal(existsSync(path.join(root, "startup")), false);
  const spec = { binding: "subscribe", callback: "send", late: "snapshot", first };
  const config = path.join(root, "registration.json");
  writeFileSync(config, JSON.stringify(spec));
  if (first) {
    const refused = (label, spec, source, length, reason, flags = []) => {
      const dir = path.join(root, label);
      mkdirSync(dir);
      const target = path.join(dir, "out");
      const entry = path.join(dir, "entry.mjs");
      const log = path.join(dir, "operations.json");
      const settings = path.join(dir, "registration.json");
      const moves = JSON.parse(readFileSync(ops, "utf8"));
      moves[0].units = Array.from({ length }, (_, i) => i);
      writeFileSync(entry, source);
      writeFileSync(log, JSON.stringify(moves));
      writeFileSync(settings, JSON.stringify(spec));
      const args = ["--callback-registration", settings, ...flags, entry, log, target];
      const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      const verdict = JSON.parse(result.stdout);
      assert.match(verdict.reason, reason);
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(target), false);
    };
    // A second writer would produce the same result. It is not the configured export.
    const substitute = text
      .replace(
        "subscribe(update);",
        `function other(incoming) { ${binding} = incoming; return snapshot; } subscribe(other);`
      )
      .replace("update as send", "update as send, other");
    refused("wrong-argument", spec, substitute, 6, /argument is not the configured export/);
    refused(
      "wrong-host",
      spec,
      text.replace("subscribe(update)", "missing(update)"),
      5,
      /unexpected registration host/
    );
    refused(
      "repeat",
      spec,
      text.replace("subscribe(update);", "subscribe(update); subscribe(update);"),
      6,
      /unsupported initializer/
    );
    refused("wrong-throw", { ...spec, late: "different" }, text, 5, /unexpected callback result binding/);
    refused("extra", { ...spec, acceptUnknown: true }, text, 5, /unknown callback registration field/);
    const atomic = /requires an atomic certified source log without other hosts/;
    refused("preview", spec, text, 5, atomic, ["--placement-only"]);
    refused("realm", spec, text, 5, atomic, ["--reference-error-realm", "node"]);
    refused("partial", spec, text, 5, atomic, ["--keep-going"]);
    // The browser premise would let the move relocate this deferred bare request.
    const bare = text.replace("subscribe(update);", 'function load() { return import("library"); } subscribe(update);');
    refused("pinned", spec, bare, 6, /unit 3 uses import\(\) or import.meta and must stay/);
    refused("browser", spec, bare, 6, atomic, ["--browser-empty-import-map"]);
    refused("promise", spec, text, 5, atomic, ["--host-promise", "ecmascript"]);
    refused("deployment", spec, text, 5, atomic, ["--deployment", config]);
    refused("duplicate", spec, text, 5, /can be specified only once/, ["--callback-registration", config]);
    refused("renames", spec, text, 5, /requires --spec-config/, ["--renames=on"]);
    for (const route of [
      [input, ops],
      ["--spec-config", config, "--modules-root", root, input, output],
    ]) {
      const denied = spawnSync(process.env.OPERATIONS, ["--callback-registration", config, ...route], {
        encoding: "utf8",
      });
      assert.equal(denied.status, 1, denied.stdout + denied.stderr);
      const rejection = JSON.parse(denied.stdout);
      assert.match(rejection.reason, atomic);
      assert.equal(rejection.certificateStartup, undefined);
      assert.equal(existsSync(output), false);
    }
  }
  const args = ["--callback-registration", config, input, ops, output];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.deepEqual(verdict.callbackRegistration, spec);
  assert.equal(verdict.reference.end, "normal");
  assert.deepEqual(verdict.certificateStartup, {
    world: "callback-registration",
    end: "normal",
    candidateCertifiedNormal: true,
  });
  assert.equal(verdict.guarantee, "all-outcomes");
  for (const name of ["entry.mjs", "cells.mjs"]) {
    assert.equal(readFileSync(path.join(output, name), "utf8"), readFileSync(path.join(checked, name), "utf8"));
  }
  const emitted = readFileSync(path.join(output, "cells.mjs"), "utf8");
  assert.ok(emitted.includes(`${to} = incoming`));
  assert.ok(emitted.includes(`let snapshot = ${to}`));
  // A toggle would also pass if every call changed the Boolean. Use fresh
  // module graphs for the repeat so each registration has one later call.
  const repeat = path.join(root, "repeat");
  cpSync(output, repeat, { recursive: true });
  const repeatInput = path.join(root, "repeat.mjs");
  writeFileSync(repeatInput, text);
  for (const [file, second] of [
    [input, !first],
    [path.join(output, "entry.mjs"), !first],
    [repeatInput, first],
    [path.join(repeat, "entry.mjs"), first],
  ]) {
    let saved;
    globalThis[spec.binding] = function (fn) {
      assert.equal(this, undefined);
      assert.equal(arguments.length, 1);
      assert.equal(saved, undefined);
      saved = fn;
      assert.throws(() => fn(spec.first), { name: "ReferenceError", message: new RegExp(spec.late) });
    };
    try {
      const mod = await load(file);
      assert.equal(saved, mod[spec.callback]);
      assert.equal(saved.name, "update");
      assert.equal(mod.current, first);
      assert.equal(mod.spare, !first);
      assert.equal(saved(second), first);
      assert.equal(mod.current, second);
      assert.equal(mod.spare, !first);
    } finally {
      delete globalThis[spec.binding];
    }
  }
}

// A failed import does not return a namespace. Keep the actual Node module
// record so we can inspect the surviving write even on rejected evaluation.
const observeRecord = `
  import assert from "node:assert/strict";
  import { readFileSync } from "node:fs";
  import { SourceTextModule } from "node:vm";
  const [, input, settings, later] = process.argv;
  const spec = JSON.parse(readFileSync(settings, "utf8"));
  const record = new SourceTextModule(readFileSync(input, "utf8"));
  await record.link(() => assert.fail("unexpected import"));
  const ns = record.namespace;
  let saved;
  let error;
  globalThis[spec.binding] = (fn) => {
    assert.equal(saved, undefined);
    assert.equal(fn, ns[spec.callback]);
    assert.notEqual(fn, ns.other);
    saved = fn;
    try {
      fn(spec.first);
    } catch (e) {
      assert.ok(e instanceof ReferenceError);
      assert.ok(e.message.includes(spec.late));
      error = e;
      if (spec.propagate) throw e;
    }
  };
  if (spec.propagate) await assert.rejects(record.evaluate(), e => e === error);
  else await record.evaluate();
  assert.ok(error);
  const observations = { callback: spec.callback, first: ns.current, tdz: spec.late };
  assert.equal(ns.current, spec.first);
  if (spec.propagate) {
    assert.throws(() => ns.snapshot, ReferenceError);
  } else {
    observations.trace = JSON.parse(later).map(bit => [saved(bit), ns.current]);
    observations.last = ns.current;
    assert.equal(saved, ns[spec.callback]);
    assert.equal(saved.name, "update");
    assert.equal(ns.snapshot, spec.first);
  }
  console.log(JSON.stringify(observations));
`;

const reentry = path.join(process.env.TEST_TMPDIR, "reentry");
mkdirSync(reentry);
const file = path.join(reentry, "entry.mjs");
const settings = path.join(reentry, "host.json");
const log = path.join(reentry, "log.json");
const program = `let flag = false;
let spare = false;
function update(bit) { flag = bit; return snapshot; }
function other(bit) { flag = bit; return snapshot; }
listen(update);
let snapshot = flag;
export { flag as current, update as send, update as alias, other, snapshot };`;
writeFileSync(file, program);
writeFileSync(
  log,
  JSON.stringify([
    {
      source: "entry.mjs",
      target: "cells.mjs",
      units: [0, 1, 2, 3, 4, 5],
      importOrder: [],
      imports: { "entry.mjs": ["cells.mjs"] },
    },
    { op: "rename", module: "cells.mjs", binding: "flag", to: "changed" },
  ])
);
const host = { binding: "listen", callback: "alias", first: true, late: "snapshot" };
function registration(label, spec, success) {
  const target = path.join(reentry, label);
  writeFileSync(settings, JSON.stringify(spec));
  const run = spawnSync(process.env.OPERATIONS, ["--callback-registration", settings, file, log, target], {
    encoding: "utf8",
  });
  assert.equal(run.status, success ? 0 : 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  if (success) {
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  } else {
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(target), false);
  }
  return verdict;
}

for (const propagate of [false, true]) {
  const spec = { ...host, propagate };
  const verdict = registration(propagate ? "uncaught" : "caught", spec, !propagate);
  assert.equal(verdict.reference.end, propagate ? "stopped" : "normal");
  if (propagate) assert.equal(verdict.reference.cause, "engine-error");
  assert.deepEqual(verdict.callbackRegistration, propagate ? spec : host);
  if (propagate) assert.equal(verdict.reference.position, 4);
  // A writer toggling the live cell instead of reading its parameter
  // would also pass a strictly alternating sequence.
  const later = [false, false, true];
  const auditArgs = [file, settings, "audit", JSON.stringify(later)];
  const audit = JSON.parse(execFileSync(process.env.DISPLAY_MOVE_RUNNER, [...auditArgs, JSON.stringify(later)]));
  const native = JSON.parse(
    execFileSync(process.execPath, [
      "--experimental-vm-modules",
      "--input-type=module",
      "-e",
      observeRecord,
      file,
      settings,
      JSON.stringify(later),
    ])
  );
  assert.deepEqual(audit, native);
  if (!propagate) {
    // The last write hides the intermediate observations from a final-state check.
    let retained;
    globalThis[spec.binding] = (fn) => {
      assert.equal(retained, undefined);
      retained = fn;
      assert.throws(() => fn(spec.first), { name: "ReferenceError", message: /snapshot/ });
    };
    try {
      const mod = await load(path.join(reentry, "caught", "entry.mjs"));
      assert.equal(retained, mod[spec.callback]);
      assert.equal(mod.current, audit.first);
      const observed = later.map((bit) => [retained(bit), mod.current]);
      assert.deepEqual(observed, [
        [true, false],
        [true, false],
        [true, true],
      ]);
      assert.deepEqual(observed, audit.trace);
      assert.equal(mod.current, audit.last);
      assert.equal(retained, mod[spec.callback]);
      assert.equal(retained.name, "update");
      assert.equal(mod.snapshot, spec.first);
    } finally {
      delete globalThis[spec.binding];
    }

    // Only the middle argument differs. Both final values and every
    // callback return still agree; the intermediate live export does not.
    const changed = spawnSync(process.env.DISPLAY_MOVE_RUNNER, [...auditArgs, JSON.stringify([false, true, true])], {
      encoding: "utf8",
    });
    assert.equal(changed.status, 1);
    assert.match(changed.stderr, /different reentry observations/);
  }
  const wrong = registration("wrong-" + propagate, { ...spec, callback: "other" }, false);
  assert.match(wrong.reason, /argument is not the configured export/);
}

// Both graphs register update and have identical writer bodies. The second
// legitimately publishes send, but cannot witness the original alias.
const reread = (dir) =>
  spawnSync(process.env.DISPLAY_MOVE_RUNNER, [file, path.join(reentry, dir), "readback", settings], {
    encoding: "utf8",
  });
writeFileSync(file, program.replace("update as alias", "other as alias"));
registration("redirected", { ...host, callback: "send" }, true);
const ownGraph = reread("redirected");
assert.equal(ownGraph.status, 0, ownGraph.stderr);
// Keep the source and installed files fixed. Only the configured export
// changes, so refusal must come from binding the retained handle.
writeFileSync(settings, JSON.stringify(host));
const wrongHost = reread("redirected");
assert.equal(wrongHost.status, 1, wrongHost.stderr);
assert.match(wrongHost.stderr, /argument is not the configured export/);
assert.match(registration("wrong-host", host, false).reason, /argument is not the configured export/);
writeFileSync(file, program);
const matching = reread("caught");
assert.equal(matching.status, 0, matching.stderr);
const wrongAlias = reread("redirected");
assert.equal(wrongAlias.status, 1, wrongAlias.stderr);
assert.match(wrongAlias.stderr, /readback mismatch in entry/);

// A string fails before the write. Invoke the same closure retained at
// registration and keep the native thrown value, even for a failing first call.
const guarded = program.replace("update(bit) {", 'update(bit) { if (typeof bit === "string") throw bit;');
writeFileSync(file, guarded);
async function deliverNative(entryFile, label, first, schedule, fresh, continueBatch = false) {
  let retained;
  globalThis.listen = (fn) => {
    assert.equal(retained, undefined);
    retained = fn;
    assert.throws(() => fn(first), { name: "ReferenceError", message: /snapshot/ });
  };
  try {
    const mod = await import(pathToFileURL(entryFile).href + "?" + label);
    assert.equal(retained, mod.alias);
    assert.equal(mod.current, first);
    const calls = [];
    const trace = [];
    let pending;
    for (const arg of schedule) {
      calls.push(arg);
      try {
        trace.push([retained(arg), mod.current]);
      } catch (error) {
        pending = error;
        if (!continueBatch) break;
      }
    }
    const last = mod.current;
    const freshTrace = fresh.map((bit) => [retained(bit), mod.current]);
    assert.equal(mod.snapshot, first);
    assert.equal(retained, mod[host.callback]);
    assert.equal(retained.name, "update");
    return { calls, trace, pending, last, freshTrace, live: mod.current };
  } finally {
    delete globalThis.listen;
  }
}

// Vary the snapshot and repeat an argument before the throw.
for (const [label, first, prior, later, fresh] of [
  ["first", true, [], [false, true], [false]],
  ["middle", true, [false, false, true, false], [false], [true, false, true]],
  ["last", false, [false, true], [], []],
]) {
  registration(label, { ...host, first }, true);
  const reason = "halt:" + label;
  const schedule = [...prior, reason, ...later];
  const audit = [file, settings, "abrupt-audit", JSON.stringify({ prior, reason, later, fresh })];
  const native = await deliverNative(file, label, first, schedule, fresh);
  const emitted = await deliverNative(path.join(reentry, label, "entry.mjs"), label, first, schedule, fresh);
  assert.deepEqual(emitted, native);
  assert.deepEqual(native.calls, [...prior, reason]);
  assert.equal(native.pending, reason);
  assert.equal(native.last, prior.at(-1) ?? first);
  assert.equal(native.live, fresh.at(-1) ?? native.last);
  assert.deepEqual(
    native.freshTrace,
    fresh.map((bit) => [first, bit])
  );
  assert.deepEqual(
    native.trace,
    prior.map((bit) => [first, bit])
  );
  const run = (observed) =>
    spawnSync(process.env.DISPLAY_MOVE_RUNNER, [...audit, JSON.stringify(observed)], { encoding: "utf8" });
  const result = run(emitted);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  if (label === "middle") {
    for (const wrong of [
      // Perturb one observation at a time without changing the final live value.
      { ...native, trace: native.trace.toReversed() },
      { ...native, calls: [...native.calls, ...later] },
      { ...native, pending: "other" },
      { ...native, calls: [...prior, "other"] },
      await deliverNative(file, "different", first, [...prior, "other", ...later], fresh),
      await deliverNative(file, "resumed", first, schedule, fresh, true),
      // Only the middle write of the new batch differs. Every return still agrees.
      await deliverNative(file, "wrong-retry", first, schedule, [true, true, true]),
    ]) {
      assert.equal(wrong.last, native.last);
      assert.equal(wrong.live, native.live);
      const rejected = run(wrong);
      assert.equal(rejected.status, 1);
      assert.match(rejected.stderr, /different abrupt observations/);
    }
  }
}
writeFileSync(file, guarded.replace("throw bit", 'throw "fixed"'));
assert.match(registration("fixed", host, false).reason, /unexpected callback body/);

// Calling the very same writer for the first time *after* initialization
// reads the original Boolean instead of throwing. The TDZ contract must
// not certify this different schedule.
writeFileSync(file, program.replace("listen(update);\nlet snapshot = flag;", "let snapshot = flag;\nlisten(update);"));
const lateVerdict = registration("late", host, false);
assert.match(lateVerdict.reason, /expected registration followed by a lexical copy/);
let lateCallback;
globalThis.listen = (fn) => {
  assert.equal(lateCallback, undefined);
  lateCallback = fn;
  assert.equal(fn(true), false);
};
try {
  const mod = await load(file);
  assert.equal(lateCallback, mod.alias);
  assert.notEqual(lateCallback, mod.other);
  assert.equal(mod.current, true);
  assert.equal(mod.snapshot, false);
  assert.equal(lateCallback(false), false);
  assert.equal(mod.current, false);
} finally {
  delete globalThis.listen;
}
