import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const callbackAfterHost = {
  target: "callback.mjs",
  importOrder: [],
  imports: { "entry.mjs": ["host.mjs", "callback.mjs"] },
};

function temp() {
  return mkdtempSync(path.join(process.env.TEST_TMPDIR, "question-"));
}

function split(allow, denial = 'throw "denied";') {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { ask, register } from "./host.mjs";
    export const marker = true;
    let live = false;
    function receive(value) { live = value; return live; }
    const question = ask;
    const saved = register;
    const allowed = question(marker);
    if (!allowed) { ${denial} }
    export const result = saved(receive);
    export const seen = live;
    export { live as current };`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { allow: ${allow}, events: [] };
    export function ask(marker) {
      host.events.push("ask");
      return marker && host.allow;
    }
    export function register(callback) {
      host.events.push("register");
      host.retained = callback;
      const value = callback(true);
      host.events.push("reply");
      return value;
    }`
  );
  const move = {
    source: "entry.mjs",
    target: "callback.mjs",
    units: [2, 3],
    importOrder: [],
    imports: { "entry.mjs": ["host.mjs", "callback.mjs"] },
  };
  const rename = { op: "rename", module: "callback.mjs", binding: "receive", to: "deliver" };
  const root = temp();
  const log = path.join(root, "ops.json");
  const out = path.join(root, "out");
  writeFileSync(log, JSON.stringify([move, rename]));
  const run = spawnSync(process.env.OPERATIONS, ["--lower-all", entry, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, allow ? 0 : 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), allow);
  if (allow) {
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal(verdict.guarantee, "all-outcomes");
  } else {
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.reference.end, "threw");
  }
  return { input, out };
}

async function observe(tree, allow, name) {
  const dir = temp();
  cpSync(tree, dir, { recursive: true });
  const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
  host.allow = allow;
  const startup = import(pathToFileURL(path.join(dir, "entry.mjs")));
  if (!allow) {
    await assert.rejects(startup, (reason) => reason === "denied");
    assert.equal(host.retained, undefined);
    return host.events;
  }
  const api = await startup;
  assert.equal(host.retained.name, name);
  assert.equal(api.result, true);
  assert.equal(api.current, true);
  assert.equal(host.retained(false), false);
  assert.equal(api.current, false);
  assert.equal(api.seen, true);
  return host.events;
}

test("both replies on original and exchanged modules, including delivery after startup", async () => {
  const { input, out } = split(true);
  for (const [tree, name] of [
    [input, "receive"],
    [out, "deliver"],
  ]) {
    assert.deepEqual(await observe(tree, true, name), ["ask", "register", "reply"]);
    assert.deepEqual(await observe(tree, false, name), ["ask"]);
  }
  split(false);
});

test("a grant recording misses a changed denial", async () => {
  const { out } = split(true, 'throw "different";');
  assert.deepEqual(await observe(out, true, "deliver"), ["ask", "register", "reply"]);
  const { host } = await import(pathToFileURL(path.join(out, "host.mjs")));
  host.allow = false;
  await assert.rejects(import(pathToFileURL(path.join(out, "entry.mjs"))), (reason) => reason === "different");
  assert.deepEqual(host.events, ["ask"]);
});

test("one choice, three outcomes: first throw, guard write, or retained registration", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  // The host can inspect the cell even when the entry fails to initialize.
  writeFileSync(
    entry,
    `import { choose, keep, host } from "./host.mjs";
    export const ticket = "ticket";
    let live = false;
    function receive(value) { live = value; return live; }
    export let touched = false;
    host.read = () => touched;
    const question = choose;
    const saved = keep;
    const choice = question(ticket);
    if (choice === "no") { touched = true; throw "closed"; }
    export const result = saved(receive);
    export const seen = live;
    export { live as current };`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { answer: "go", record: true, events: [] };
    export function choose(ticket) {
      if (host.record) host.events.push(ticket);
      if (host.answer === "offline") throw "offline";
      return host.answer;
    }
    export function keep(callback) {
      if (host.events[0] !== "ticket") throw "missing choice";
      host.events.push("keep");
      host.retained = callback;
      return callback(true);
    }`
  );
  const root = temp();
  const log = path.join(root, "ops.json");
  const out = path.join(root, "out");
  const move = {
    source: "entry.mjs",
    target: "callback.mjs",
    units: [2, 3],
    importOrder: [],
    imports: { "entry.mjs": ["host.mjs", "callback.mjs"] },
  };
  const rename = { op: "rename", module: "callback.mjs", binding: "receive", to: "deliver" };
  writeFileSync(log, JSON.stringify([move, rename]));
  const run = spawnSync(process.env.OPERATIONS, ["--lower-all", entry, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).certificateStartup.candidateCertifiedNormal, true);

  async function play(tree, answer, { mutate = false, record = true } = {}) {
    const dir = temp();
    cpSync(tree, dir, { recursive: true });
    const file = path.join(dir, "entry.mjs");
    if (mutate) {
      const code = readFileSync(file, "utf8");
      assert.match(code, /touched = true;/);
      writeFileSync(file, code.replace("touched = true;", ""));
    }
    const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
    host.answer = answer;
    host.record = record;
    const start = import(pathToFileURL(file));
    if (!record && answer === "go") {
      await assert.rejects(start, (reason) => reason === "missing choice");
      assert.deepEqual(host.events, []);
      assert.equal(host.retained, undefined);
    } else if (answer !== "go") {
      const expected = answer === "offline" ? "offline" : "closed";
      await assert.rejects(start, (reason) => reason === expected);
      assert.deepEqual(host.events, record ? ["ticket"] : []);
      assert.equal(host.retained, undefined);
    } else {
      const api = await start;
      assert.deepEqual(host.events, ["ticket", "keep"]);
      assert.equal(host.retained.name, tree === input ? "receive" : "deliver");
      assert.equal(api.current, true);
      assert.equal(api.result, true);
      assert.equal(host.retained(false), false);
      assert.equal(api.current, false);
      assert.equal(api.seen, true);
    }
    return host.read();
  }

  for (const tree of [input, out]) {
    assert.equal(await play(tree, "offline"), false);
    assert.equal(await play(tree, "no"), true);
    assert.equal(await play(tree, "go"), false);
    // Suppress only the event. The reply and guard stay unchanged, but
    // the next request can no longer register the callback.
    assert.equal(await play(tree, "offline", { record: false }), false);
    assert.equal(await play(tree, "no", { record: false }), true);
    assert.equal(await play(tree, "go", { record: false }), false);
  }
  // A recording of approval alone cannot detect the missing guard write.
  assert.equal(await play(out, "go", { mutate: true }), false);
  assert.equal(await play(out, "no", { mutate: true }), false);
});

function splitConfirmation(entry, layout, units = [2, 3]) {
  const root = temp();
  const log = path.join(root, "ops.json");
  const out = path.join(root, "out");
  const move = {
    source: "entry.mjs",
    units,
    ...layout,
  };
  const rename = { op: "rename", module: "callback.mjs", binding: "receive", to: "deliver" };
  writeFileSync(log, JSON.stringify([move, rename]));
  const run = spawnSync(process.env.OPERATIONS, ["--lower-all", entry, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(out, "callback.mjs"), "utf8"), /function deliver\(/);
  return out;
}

test("a first return supplies the second request and both later replies keep the prefix", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { host, open, confirm } from "./host.mjs";
    export const ticket = "ticket";
    export const idle = "idle";
    function receive(value) { return value; }
    export let live = idle;
    host.read = () => live;
    const start = open;
    const finish = confirm;
    const token = start(ticket);
    live = token;
    const answer = finish(live);
    live = receive(answer);`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { mode: "accepted", events: [], corrupt: false };
    export function open(ticket) {
      if (ticket !== "ticket") throw "wrong ticket";
      host.events.push("open");
      if (host.mode === "offline") throw "offline";
      return "token";
    }
    export function confirm(token) {
      if (host.events[0] !== "open" || token !== "token") throw "wrong prefix";
      host.before = host.read();
      if (host.mode === "expired") {
        host.events.push(host.corrupt ? "wrong" : "expired");
        throw "expired";
      }
      host.events.push("accepted");
      return "accepted";
    }`
  );
  const out = splitConfirmation(entry, callbackAfterHost);

  async function play(tree, mode, corrupt = false) {
    const dir = temp();
    cpSync(tree, dir, { recursive: true });
    const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
    host.mode = mode;
    host.corrupt = corrupt;
    const start = import(pathToFileURL(path.join(dir, "entry.mjs")));
    if (mode === "accepted") assert.equal((await start).live, "accepted");
    else await assert.rejects(start, (reason) => reason === mode);
    assert.equal(host.before, mode === "offline" ? undefined : "token");
    assert.equal(host.read(), { offline: "idle", expired: "token", accepted: "accepted" }[mode]);
    return host.events;
  }

  for (const tree of [input, out]) {
    assert.deepEqual(await play(tree, "offline"), ["open"]);
    assert.deepEqual(await play(tree, "accepted"), ["open", "accepted"]);
    assert.deepEqual(await play(tree, "expired"), ["open", "expired"]);
    // Same thrown value and live cell. Only the unrecorded effect changed.
    assert.deepEqual(await play(tree, "accepted", true), ["open", "accepted"]);
    assert.deepEqual(await play(tree, "expired", true), ["open", "wrong"]);
  }
});

test("the third request sees both earlier writes and its throw skips the continuation", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { host, open, verify, confirm } from "./host.mjs";
    export const ticket = "ticket";
    export const idle = "idle";
    function receive(value) { return value; }
    export let live = idle;
    host.read = () => live;
    const start = open;
    const validate = verify;
    const finish = confirm;
    const token = start(ticket);
    live = token;
    const permit = validate(live);
    live = permit;
    const answer = finish(live);
    live = receive(answer);`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { mode: "accepted", events: [], corrupt: false };
    export function open(ticket) {
      host.events.push(["open", ticket, host.read()]);
      if (host.mode === "offline") throw "offline";
      return "token";
    }
    export function verify(token) {
      host.events.push(["verify", token, host.read()]);
      if (host.mode === "denied") throw "denied";
      return "permit";
    }
    export function confirm(permit) {
      host.events.push(["confirm", permit, host.read()]);
      if (host.mode === "expired") {
        host.events.push(host.corrupt ? "wrong" : "expired");
        throw "expired";
      }
      host.events.push("accepted");
      return "accepted";
    }`
  );
  const out = splitConfirmation(entry, callbackAfterHost);
  const opened = [["open", "ticket", "idle"]];
  const verified = [...opened, ["verify", "token", "token"]];
  const confirmed = [...verified, ["confirm", "permit", "permit"]];
  for (const tree of [input, out]) {
    async function play(mode, live, corrupt = false) {
      const dir = temp();
      cpSync(tree, dir, { recursive: true });
      const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
      host.mode = mode;
      host.corrupt = corrupt;
      const start = import(pathToFileURL(path.join(dir, "entry.mjs")));
      if (mode === "accepted") assert.equal((await start).live, live);
      else await assert.rejects(start, (reason) => reason === mode);
      assert.equal(host.read(), live);
      return host.events;
    }
    assert.deepEqual(await play("offline", "idle"), opened);
    assert.deepEqual(await play("denied", "token"), verified);
    assert.deepEqual(await play("accepted", "accepted"), [...confirmed, "accepted"]);
    assert.deepEqual(await play("expired", "permit"), [...confirmed, "expired"]);
    assert.deepEqual(await play("expired", "permit", true), [...confirmed, "wrong"]);
  }
});

test("retained reentry keeps the live alias after a callback return or throw", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { host, register, adjust, confirm } from "./host.mjs";
    export const marker = true;
    export let live = null;
    function receive(next) {
      live = next;
      if (next) throw "delivery";
      return next;
    }
    host.read = () => live;
    const saved = register;
    const finish = confirm;
    export const result = saved(receive);
    export let mirror = adjust(live);
    export const answer = finish(receive);
    export { live as current };`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { argument: false, mode: "accepted", events: [] };
    export function register(callback) {
      host.callback = callback;
      host.events.push(["register", host.read()]);
      try {
        host.events.push(["return", callback(host.argument), host.read()]);
      } catch (error) {
        host.events.push(["throw", error, host.read()]);
      }
      if (host.mode === "closed") throw "closed";
      return true;
    }
    export function adjust(value) {
      host.events.push(["adjust", value]);
      return value;
    }
    export function confirm(callback) {
      host.events.push(["confirm", callback === host.callback, host.read()]);
      if (host.mode === "expired") throw "expired";
      return "accepted";
    }`
  );
  const out = splitConfirmation(entry, callbackAfterHost);
  for (const tree of [input, out]) {
    for (const argument of [false, true]) {
      for (const mode of ["closed", "expired", "accepted"]) {
        const dir = temp();
        cpSync(tree, dir, { recursive: true });
        const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
        host.argument = argument;
        host.mode = mode;
        const start = import(pathToFileURL(path.join(dir, "entry.mjs")));
        if (mode === "accepted") {
          const api = await start;
          assert.equal(api.answer, "accepted");
          assert.equal(api.result, true);
          assert.equal(api.current, argument);
          const deliver = host.callback;
          if (argument) assert.equal(deliver(false), false);
          else
            assert.throws(
              () => deliver(true),
              (reason) => reason === "delivery"
            );
          assert.equal(api.live, !argument);
          assert.equal(api.current, !argument);
          assert.equal(api.mirror, argument);
        } else {
          await assert.rejects(start, (reason) => reason === mode);
          assert.equal(host.read(), argument);
        }
        const events = [["register", null], argument ? ["throw", "delivery", true] : ["return", false, false]];
        if (mode !== "closed") events.push(["adjust", argument], ["confirm", true, argument]);
        assert.deepEqual(host.events, events);
      }
    }
  }
});

test("the host can recover and reenter the same callback before registration ends", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { host, register, adjust } from "./host.mjs";
    export const marker = true;
    export let stamp = null;
    export let live = null;
    function receive(next) {
      live = next;
      stamp = adjust(next);
      if (next) throw "delivery";
      return next;
    }
    host.read = () => [live, stamp];
    const saved = register;
    export const result = saved(receive);
    export const seen = live;
    export { live as current };`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { first: true, close: false, drift: false, reports: [] };
    export function adjust(value) {
      return host.drift && !host.reports.length ? !value : value;
    }
    export function register(callback) {
      host.callback = callback;
      for (const arg of [host.first, !host.first]) {
        const deliver = host.callback;
        try {
          host.reports.push([deliver(arg), ...host.read()]);
        } catch (error) {
          host.reports.push([error, ...host.read()]);
        }
        if (host.close) throw "closed";
      }
      return true;
    }`
  );
  const out = splitConfirmation(
    entry,
    { target: "callback.mjs", importOrder: ["host.mjs"], imports: { "entry.mjs": ["host.mjs", "callback.mjs"] } },
    [2, 3, 4]
  );
  for (const tree of [input, out]) {
    async function play(first, close = false, drift = false) {
      const dir = temp();
      cpSync(tree, dir, { recursive: true });
      const { host } = await import(pathToFileURL(path.join(dir, "host.mjs")));
      Object.assign(host, { first, close, drift });
      const start = import(pathToFileURL(path.join(dir, "entry.mjs")));
      if (close) {
        await assert.rejects(start, (reason) => reason === "closed");
        assert.deepEqual(host.read(), [first, first]);
      } else {
        const api = await start;
        assert.equal(api.result, true);
        assert.deepEqual([api.live, api.current, api.seen, api.stamp], Array(4).fill(!first));
      }
      return host.reports;
    }
    const failed = ["delivery", true, true];
    const returned = [false, false, false];
    assert.deepEqual(await play(true, true), [failed]);
    assert.deepEqual(await play(true), [failed, returned]);
    assert.deepEqual(await play(false), [returned, failed]);
    assert.deepEqual(await play(true, false, true), [["delivery", true, false], returned]);
  }
});

test("confirmation sees the registered callback after two deliveries", async () => {
  const input = temp();
  const entry = path.join(input, "entry.mjs");
  writeFileSync(
    entry,
    `import { host, register, adjust, confirm } from "./host.mjs";
    export const marker = true;
    export let live = null;
    export let twin = null;
    function receive(next) {
      live = next;
      if (next) throw "delivery";
      return next;
    }
    host.read = () => live;
    const saved = register;
    const finish = confirm;
    export const result = saved(receive);
    export const stamp = adjust(live);
    export const answer = finish(receive);
    export { live as current };`
  );
  writeFileSync(
    path.join(input, "host.mjs"),
    `export const host = { first: true, mode: "accepted", reports: [] };
    export function register(callback) {
      host.saved = callback;
      for (const arg of [host.first, !host.first]) {
        try { host.reports.push([callback(arg), host.read()]); }
        catch (reason) { host.reports.push([reason, host.read()]); }
      }
      if (host.mode === "closed") throw "closed";
      return true;
    }
    export function adjust(value) { host.stamp = value; return value; }
    export function confirm(callback) {
      host.same = callback === host.saved;
      if (host.mode === "expired") throw "expired";
      return "accepted";
    }`
  );
  const out = splitConfirmation(entry, callbackAfterHost, [2, 3, 4]);
  for (const tree of [input, out]) {
    for (const first of [false, true]) {
      for (const mode of ["closed", "accepted", "expired"]) {
        const root = temp();
        cpSync(tree, root, { recursive: true });
        const { host } = await import(pathToFileURL(path.join(root, "host.mjs")));
        Object.assign(host, { first, mode });
        const start = import(pathToFileURL(path.join(root, "entry.mjs")));
        if (mode === "accepted") {
          const api = await start;
          assert.deepEqual([api.result, api.answer, api.current, api.stamp], [true, mode, !first, !first]);
        } else {
          await assert.rejects(start, (reason) => reason === mode);
        }
        assert.deepEqual(
          host.reports,
          [first, !first].map((arg) => [arg ? "delivery" : false, arg])
        );
        assert.equal(host.stamp, mode === "closed" ? undefined : !first);
        assert.equal(host.same, mode === "closed" ? undefined : true);
        assert.equal(host.read(), !first);
      }
    }
  }
});
