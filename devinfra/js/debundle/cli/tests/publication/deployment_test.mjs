import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { hostFlags } from "../../check_move.mjs";

const entry = `
  const marker = [1];
  if (!self || !window || self !== window || window !== globalThis) throw 10;
  if (navigator.userAgent === "Agent A") {
    if (navigator.platform !== "Platform A") throw 1;
    if (location.origin !== "https://a.example") throw 2;
    if (typeof Worker !== "undefined") throw 3;
    if ("clipboard" in navigator) throw 4;
    if (devicePixelRatio !== 1.25 || window.devicePixelRatio !== devicePixelRatio) throw 11;
  } else {
    if (navigator.userAgent !== "Agent B") throw 5;
    if (navigator.platform !== "Platform B") throw 6;
    if (location.origin !== "https://b.example") throw 7;
    if (typeof Worker !== "function") throw 8;
    if (!("clipboard" in navigator)) throw 9;
    if (devicePixelRatio !== 2 || window.devicePixelRatio !== devicePixelRatio) throw 12;
  }
  if (!("top" in self) || top !== window.top) throw 11;
  if ((self === top) !== (navigator.userAgent === "Agent A")) throw 12;
  if (("showOpenFilePicker" in self) !== (navigator.userAgent === "Agent B")) throw 13;
  export { marker };
`;

const first = {
  version: 1,
  profile: "window",
  origin: "https://a.example",
  devicePixelRatio: 1.25,
  navigator: { userAgent: "Agent A", platform: "Platform A" },
  features: { workerType: "undefined", clipboard: false, topLevel: true, openFilePicker: false },
};
const second = {
  version: 1,
  profile: "window",
  origin: "https://b.example",
  devicePixelRatio: 2,
  navigator: { userAgent: "Agent B", platform: "Platform B" },
  features: { workerType: "function", clipboard: true, topLevel: false, openFilePicker: true },
};

function split(deployment, flags = [], sourceText = entry) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "window-deployment-"));
  const source = path.join(root, "entry.mjs");
  const ops = path.join(root, "operations.json");
  const config = path.join(root, "deployment.json");
  const out = path.join(root, "out");
  writeFileSync(source, sourceText);
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "marker.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["marker.mjs"] },
      },
    ])
  );
  if (deployment) writeFileSync(config, JSON.stringify(deployment));
  const profile = deployment ? ["--deployment", config] : [];
  const run = spawnSync(process.env.DEBUNDLE, [...flags, ...profile, source, ops, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  return { status: run.status, verdict: JSON.parse(run.stdout), out, source };
}

test("Window startup preserves argument order and local effects across the split", () => {
  const program = `const marker = 7;
    let index = 0;
    export let observed;
    function record(value, first, second) { observed = [value, first, second]; }
    export const result = record(marker, ++index, ++index) === undefined;`;
  const { status, verdict, out, source } = split(first, [], program);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.mode, "certified-startup");
  assert.deepEqual(verdict.deployment, first);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.hostPromises, undefined);
  assert.ok(existsSync(path.join(out, "marker.mjs")));
  const original = observeModule(source);
  assert.deepEqual(original, { output: "", exports: { observed: [7, 1, 2], result: true } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("neither a Window deployment nor its startup identities supply a console", () => {
  for (const [deployment, flags, world] of [
    [first, [], "deployment"],
    [undefined, ["--host-promise", "window-startup"], "reference"],
  ]) {
    for (const [receiver, missing] of [
      ["console", { kind: "binding", name: "console" }],
      ["window.console", { kind: "property", receiver: "window", key: "console" }],
    ]) {
      const { status, verdict, out } = split(deployment, flags, `const marker = 7; ${receiver}.log(marker);`);
      assert.equal(status, 1, JSON.stringify(verdict));
      assert.equal(verdict.status, "rejected");
      assert.equal(verdict.reference.world, world);
      assert.equal(verdict.reference.end, "stopped");
      assert.deepEqual(verdict.reference.unansweredHostRef, missing);
      assert.equal(verdict.certificateStartup, undefined);
      assert.equal(existsSync(out), false);
    }
  }
});

test("the same bundle completes in two configured Windows", () => {
  for (const deployment of [first, second]) {
    const { status, verdict, out } = split(deployment);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.reference.world, "deployment");
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.world, "deployment");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(verdict.deployment, deployment);
    assert.equal(verdict.hostPromises, undefined);
    assert.ok(existsSync(path.join(out, "marker.mjs")));
  }
});

test("the bare global object cannot replace Window aliases, even in dead code", () => {
  for (const flags of [
    ["--host-promise", "ecmascript-global"],
    ["--host-promise", "window-startup", "--host-promise", "ecmascript-global"],
    ["--reference-string-compilation", "--host-promise", "ecmascript-global", "--host-promise", "ecmascript"],
  ]) {
    const { status, verdict, out } = split(first, flags, "const marker = 1; export { marker };");
    assert.equal(status, 1);
    assert.match(verdict.reason, /ecmascript-global.*(Window deployment|window-startup)/);
    assert.equal(verdict.reference, undefined);
    assert.equal(existsSync(out), false);
  }
});

test("the Window document is truthy through the global object", () => {
  const source = `
    const marker = 1;
    const present = globalThis?.document ? true : false;
    if (!present) throw 1;
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a negative document probe cannot hide a profile value", () => {
  const source = `
    const marker = 1;
    if (!("nodeType" in document) || document.nodeType !== 9 || "nodeType" in window) throw 1;
    export { marker };
  `;
  const check = (documentPresence) =>
    split(
      {
        version: 1,
        profile: "window",
        features: { windowPresence: { nodeType: false } },
        dom: { documentPresence },
      },
      [],
      source
    );
  const consistent = check({ nodeType: true });
  assert.equal(consistent.status, 0, JSON.stringify(consistent.verdict));
  for (const key of ["nodeType", "getElementById", "addEventListener"]) {
    const { status, verdict, out } = check({ [key]: false });
    assert.equal(status, 1);
    assert.match(verdict.reason, /dom\.documentPresence: .*: present in the Window profile/);
    assert.equal(existsSync(out), false);
  }
});

for (const key of ["createElement", "createTextNode"]) {
  test(`document presence agrees with the deployed ${key} method`, () => {
    const check = (present) => {
      const dom = { documentPresence: { [key]: present } };
      const source = `
        const marker = 1;
        const alias = document;
        if (("${key}" in alias) !== ${present} || typeof document.${key} !== "function") throw 1;
        export { marker };
      `;
      return split({ version: 1, profile: "window", dom }, [], source);
    };
    const consistent = check(true);
    assert.equal(consistent.status, 0, JSON.stringify(consistent.verdict));
    const { status, verdict, out } = check(false);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.ok(verdict.reason.includes(`dom.documentPresence.${key}`), verdict.reason);
    assert.equal(verdict.reference, undefined);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  });
}

test("declared DOM observations supply interfaces and presence probes", () => {
  const deployment = {
    version: 1,
    profile: "window",
    dom: {
      windowInterfaces: ["Element"],
      documentPresence: { oninput: true, documentMode: false },
      inlineStylePresence: { transition: true, MozTransition: false },
      nativeReplaceChildren: true,
    },
  };
  const source = `
    const marker = 1;
    if (!Element.prototype.replaceChildren || window.Element !== Element) throw 1;
    if (!("oninput" in document) || "documentMode" in document) throw 2;
    const style = document.createElement("div").style;
    if (!("transition" in style) || "MozTransition" in style) throw 3;
    export { marker };
  `;
  const { status, verdict } = split(deployment, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const omitted = split({ version: 1, profile: "window" }, [], source);
  assert.equal(omitted.status, 1);
  assert.equal(omitted.verdict.reference.end, "stopped");
  assert.match(omitted.verdict.reference.reason, /unsupported host reference Element/);
});

test("Window startup reads listener options and propagates getter exceptions", () => {
  const source = `
    const marker = 1;
    let seen = "";
    const listener = { handleEvent() { throw 1; } };
    const options = {
      get capture() { seen += "c"; return false; },
      get passive() {
        seen += "p";
        document.addEventListener("nested", listener);
        return true;
      },
    };
    window.addEventListener("test", listener, options);
    window.removeEventListener("test", listener, options);
    if (seen !== "cpc") throw 2;
    let caught = false;
    try {
      window.addEventListener("test", listener, { get once() { throw 3; } });
    } catch (error) {
      caught = error === 3;
    }
    if (!caught) throw 4;
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Window startup registers and removes a bound listener", () => {
  const source = `
    const marker = 1;
    function listener() { throw 1; }
    const bound = listener.bind(window);
    window.addEventListener("test", bound);
    window.removeEventListener("test", bound);
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

function nativeCheckpoint(source) {
  const run = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `
    globalThis.window = globalThis;
    const errors = [];
    process.on("uncaughtException", e => errors.push(e));
    ${source}
    setImmediate(() => console.log(JSON.stringify([order, errors])));
  `,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

const checkpoint = (fail, expected = "abcde") => `
    const marker = 1;
    let order = "";
    const record = value => { order += value; };
    Promise.resolve().then(() => {
      record("a");
      window.queueMicrotask(() => record("d"));
    });
    function callback(arg) {
      if (this !== undefined || arg !== undefined) throw 4;
      record("b");
      Promise.resolve().then(() => {
        record("e");
        queueMicrotask(() => { if (order !== "${expected}") throw 5; });
      });
      ${fail ? "throw 7;" : ""}
    }
    if (queueMicrotask(callback, "ignored") !== undefined) throw 2;
    Promise.resolve().then(() => record("c"));
    if (order !== "") throw 3;
    export { marker };
  `;

test("Window startup interleaves reactions and callbacks, including nested jobs", () => {
  const source = checkpoint(false);
  const native = nativeCheckpoint(source);
  assert.deepEqual(native, ["abcde", []]);
  const { status, verdict } = split(first, ["--host-promise", "ecmascript"], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  // A separate Promise-first drain would put c before b. Require evidence
  // that the final nested check actually ran, even on the candidate path.
  const wrong = checkpoint(false, "acbde");
  assert.deepEqual(nativeCheckpoint(wrong), ["abcde", [5]]);
  const refused = split(first, ["--host-promise", "ecmascript"], wrong);
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reference.reason, /uncaught exception in queueMicrotask callback/);
  assert.equal(existsSync(refused.out), false);
});

test("Window callbacks bracket the thenable job before its reaction", () => {
  const program = (expected) => `
    const marker = 1;
    let order = "";
    queueMicrotask(() => { order += "a"; });
    const item = {
      get then() {
        order += "g";
        queueMicrotask(() => { order += "b"; });
        return function(resolve) { order += "c"; resolve("e"); };
      }
    };
    Promise.resolve(item).then(value => { order += value; });
    queueMicrotask(() => {
      order += "d";
      queueMicrotask(() => { if (order !== "${expected}") throw 6; });
    });
    export { marker };
  `;
  const source = program("gabcde");
  assert.deepEqual(nativeCheckpoint(source), ["gabcde", []]);
  const run = split(first, ["--host-promise", "ecmascript"], source);
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  assert.equal(run.verdict.certificateStartup.candidateCertifiedNormal, true);

  const earlyReaction = program("gabced");
  assert.deepEqual(nativeCheckpoint(earlyReaction), ["gabcde", [6]]);
  const refused = split(first, ["--host-promise", "ecmascript"], earlyReaction);
  assert.equal(refused.status, 1);
  assert.match(refused.verdict.reference.reason, /uncaught exception in queueMicrotask callback/);
  assert.equal(existsSync(refused.out), false);
});

test("an uncaught microtask exception cannot certify a normal deployment", () => {
  const source = checkpoint(true);
  assert.deepEqual(nativeCheckpoint(source), ["abcde", [7]]);
  const { status, verdict, out } = split(first, ["--host-promise", "ecmascript"], source);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /uncaught exception in queueMicrotask callback/);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("Window queueMicrotask throws synchronously for missing and noncallable callbacks", () => {
  const source = `
    const marker = 1;
    let rejected = 0;
    try { queueMicrotask(); } catch { rejected += 1; }
    try { window.queueMicrotask({}); } catch { rejected += 1; }
    if (rejected !== 2) throw 1;
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Window queueMicrotask stops when callback callability is unmodeled", () => {
  const source = `
    const marker = 1;
    queueMicrotask(top);
    export { marker };
  `;
  const { status, verdict, out } = split({ version: 1, profile: "window", features: { topLevel: false } }, [], source);
  assert.equal(status, 1);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /top window/);
  assert.equal(existsSync(out), false);
});

test("Window startup preserves MessageChannel port identity and handler state", () => {
  const source = `
    const marker = 1;
    const channel = new MessageChannel();
    const port = channel.port1;
    const other = channel.port2;
    const second = new MessageChannel();
    if (typeof channel !== "object" || typeof port !== "object") throw 1;
    if (port !== channel.port1 || port === other || port === second.port1 || channel === second) throw 2;
    function handler() { throw 3; }
    if (port.onmessage !== null) throw 4;
    port.onmessage = handler;
    if (port.onmessage !== handler || other.onmessage !== null) throw 5;
    port.onmessage = null;
    if (port.onmessage !== null) throw 6;
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Window startup leaves MessagePort posting unanswered", () => {
  const source = `
    const marker = 1;
    new MessageChannel().port2.postMessage(0);
    export { marker };
  `;
  const { status, verdict, out } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 1);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /MessagePort.*postMessage/);
  assert.equal(existsSync(out), false);
});

test("Window startup can observe window.event outside event dispatch", () => {
  const source = `
    const marker = 1;
    if (window.event !== undefined) throw 1;
    export { marker };
  `;
  const deployment = { version: 1, profile: "window" };
  const observed = split({ ...deployment, features: { outsideEvent: true } }, [], source);
  assert.equal(observed.status, 0, JSON.stringify(observed.verdict));
  assert.equal(observed.verdict.certificateStartup.candidateCertifiedNormal, true);

  const undeclared = split(deployment, [], source);
  assert.equal(undeclared.status, 1);
  assert.equal(undeclared.verdict.reference.end, "stopped");
  assert.match(undeclared.verdict.reference.reason, /window\.event/);
  assert.equal(existsSync(undeclared.out), false);
});

test("Window startup uses declared clipboard method presence", () => {
  const source = `
    const marker = 1;
    if (!("clipboard" in navigator) || !("readText" in navigator.clipboard)) throw 1;
    if ("writeText" in navigator.clipboard || !("ClipboardItem" in window)) throw 2;
    export { marker };
  `;
  const observed = split(
    {
      version: 1,
      profile: "window",
      features: {
        clipboard: { available: true, readText: true, writeText: false, item: true },
      },
    },
    [],
    source
  );
  assert.equal(observed.status, 0, JSON.stringify(observed.verdict));
  assert.equal(observed.verdict.certificateStartup.candidateCertifiedNormal, true);

  const undeclared = split({ version: 1, profile: "window", features: { clipboard: true } }, [], source);
  assert.equal(undeclared.status, 1);
  assert.equal(undeclared.verdict.reference.end, "stopped");
  assert.match(undeclared.verdict.reference.reason, /readText/);
  assert.equal(existsSync(undeclared.out), false);
});

test("an explicitly absent feature yields false, while an omitted feature leaves startup unknown", () => {
  const { status, verdict, out } = split({ ...first, features: { workerType: "undefined" } });
  assert.equal(status, 1);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /clipboard/);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("an omitted file picker feature leaves the presence query unanswered", () => {
  const features = { ...first.features };
  delete features.openFilePicker;
  const { status, verdict } = split({ ...first, features });
  assert.equal(status, 1);
  assert.match(verdict.reference.reason, /showOpenFilePicker/);
});

test("an omitted navigator string leaves only that read unanswered", () => {
  const { status, verdict } = split({ ...first, navigator: { userAgent: "Agent A" } });
  assert.equal(status, 1);
  assert.match(verdict.reference.reason, /navigator.*platform/);
});

test("startup data and equivalence assumptions have distinct verdict fields", () => {
  const { status, verdict } = split(first, hostFlags({ builtins: ["ecmascript", "window"] }));
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(verdict.deployment, first);
  assert.ok(verdict.hostPromises.some(({ id }) => id === "window-startup"));
  assert.ok(verdict.hostPromises.every(({ text }) => !text.includes("Agent A")));
});

test("invalid and unknown deployment fields are refused before publication", () => {
  for (const [deployment, field] of [
    [{ ...first, version: 2 }, /deployment\.version/],
    [{ ...first, profile: "node" }, /deployment\.profile/],
    [{ ...first, devicePixelRatio: 0 }, /deployment\.devicePixelRatio/],
    [{ ...first, devicePixelRatio: "2" }, /deployment\.devicePixelRatio/],
    [{ ...first, navigator: { platform: 42 } }, /navigator\.platform/],
    [{ ...first, features: { workerType: "missing" } }, /features\.workerType/],
    [{ ...first, features: { clipboard: null } }, /features\.clipboard/],
    [{ ...first, features: { topLevel: "true" } }, /features\.topLevel/],
    [{ ...first, features: { topLevel: true, windowPresence: { top: false } } }, /features\.windowPresence\.top/],
    [{ ...first, features: { openFilePicker: "true" } }, /features\.openFilePicker/],
    [
      { ...first, features: { openFilePicker: false, windowPresence: { showOpenFilePicker: true } } },
      /features\.windowPresence\.showOpenFilePicker/,
    ],
    [{ ...first, features: { stringCompilation: true } }, /features\.stringCompilation/],
    [{ ...first, now: [123] }, /deployment\.now/],
  ]) {
    const { status, verdict, out } = split(deployment);
    assert.equal(status, 1);
    assert.match(verdict.reason, field);
    assert.equal(existsSync(out), false);
  }
});

test("Window membership agrees with a numeric global, its property and typeof", () => {
  const input = `
    const marker = 1;
    if (!("devicePixelRatio" in self)) throw 1;
    if (typeof devicePixelRatio !== "number" || devicePixelRatio !== 2) throw 2;
    if (window.devicePixelRatio !== devicePixelRatio) throw 3;
    export { marker };
  `;
  const check = (present) =>
    split(
      {
        version: 1,
        profile: "window",
        devicePixelRatio: 2,
        features: { windowPresence: { devicePixelRatio: present } },
      },
      [],
      input
    );

  const consistent = check(true);
  assert.equal(consistent.status, 0, JSON.stringify(consistent.verdict));
  assert.equal(consistent.verdict.reference.end, "normal");
  assert.equal(consistent.verdict.certificateStartup.candidateCertifiedNormal, true);

  const { status, verdict, out } = check(false);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.match(verdict.reason, /features\.windowPresence\.devicePixelRatio/);
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("undefined and unanswered Window reads allow either membership answer", () => {
  for (const present of [true, false]) {
    const features = { outsideEvent: true, windowPresence: { event: present, optionalFeature: present } };
    const input = `
      const marker = 1;
      if (window.event !== undefined) throw 1;
      if (("event" in window) !== ${present}) throw 2;
      if (("optionalFeature" in window) !== ${present}) throw 3;
      export { marker };
    `;
    const { status, verdict } = split({ version: 1, profile: "window", features }, [], input);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  }
});

test("Window presence observations distinguish absent, present and omitted properties", () => {
  const input = `
    const marker = 1;
    if ("netscape" in window || !("ResizeObserver" in self)) throw 1;
    export { marker };
  `;
  const features = { windowPresence: { netscape: false, ResizeObserver: true } };
  const configured = split({ version: 1, profile: "window", features }, [], input);
  assert.equal(configured.status, 0, JSON.stringify(configured.verdict));
  assert.equal(configured.verdict.certificateStartup.candidateCertifiedNormal, true);
  const omitted = split({ version: 1, profile: "window", features: {} }, [], input);
  assert.equal(omitted.status, 1);
  assert.match(omitted.verdict.reference.reason, /netscape/);
});

test("feature probes and DOM interfaces must agree on presence and global type", () => {
  const clipboard = { available: true, item: false };
  const interfaces = (name) => ({ windowInterfaces: [name] });
  for (const [fields, reason] of [
    [{ features: { clipboard, windowPresence: { ClipboardItem: true } } }, /features\.clipboard\.item/],
    [{ features: { clipboard }, dom: interfaces("ClipboardItem") }, /dom\.windowInterfaces: ClipboardItem/],
    [{ features: { workerType: "undefined" }, dom: interfaces("Worker") }, /dom\.windowInterfaces: Worker/],
    [
      { features: { workerType: "function" }, startup: { undefinedGlobals: ["Worker"] } },
      /startup\.undefinedGlobals: Worker/,
    ],
  ]) {
    const { status, verdict, out } = split({ version: 1, profile: "window", ...fields });
    assert.equal(status, 1);
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
  }
  const features = { workerType: "function", clipboard, windowPresence: { ClipboardItem: false } };
  const control = split(
    { version: 1, profile: "window", features, dom: interfaces("Worker") },
    [],
    'if (typeof Worker !== "function" || "ClipboardItem" in window) throw 1; export const marker = 1;'
  );
  assert.equal(control.status, 0, JSON.stringify(control.verdict));
});

test("invalid Window presence and contradictions with the profile are refused", () => {
  for (const [windowPresence, reason] of [
    [{ ResizeObserver: "true" }, /features\.windowPresence: ResizeObserver/],
    [{ navigator: false }, /navigator: present in the Window profile/],
  ]) {
    const result = split({ version: 1, profile: "window", features: { windowPresence } });
    assert.equal(result.status, 1);
    assert.match(result.verdict.reason, reason);
  }
});

test("a stock Window allocates detached images and accepts SVG sources", () => {
  const input = `const marker = 1;
    const image = document.createElement("img");
    const other = document.createElement("img");
    if (image === other) throw 1;
    image.src = "data:image/svg+xml,%3Csvg%3E";
    export { marker };`;
  const deployment = { version: 1, profile: "window" };
  const { status, verdict } = split(deployment, [], input);
  assert.equal(status, 0, JSON.stringify(verdict.reference));
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const rejected = split(deployment, [], input.replace('"img"', '"video"'));
  assert.equal(rejected.status, 1);
  assert.match(rejected.verdict.reference.reason, /createElement requests another tag/);
});

test("host promises cannot override deployment observations, even before a probe runs", () => {
  const worker = ["--host-promise", "typeof-undefined:Worker"];
  const probe = 'const marker = 1; if (typeof Worker !== "undefined") throw 1; export { marker };';
  const dead = "const marker = 1; export { marker };";
  for (const [deployment, flags, program, reason] of [
    [second, worker, probe, /typeof Worker/],
    [second, ["--placement-only", ...worker], dead, /typeof Worker/],
    [second, ["--host-promise", "window-property-undefined:devicePixelRatio"], dead, /window\.devicePixelRatio/],
    [first, ["--host-promise", "typeof-undefined:document"], dead, /typeof document/],
    [{ ...first, features: { windowPresence: { devicePixelRatio: false } } }, [], dead, /devicePixelRatio/],
  ]) {
    const { status, verdict, out } = split(deployment, flags, program);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, reason);
    assert.equal(verdict.reference, undefined);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  const absent = { ...first, features: { workerType: "undefined", windowPresence: { Worker: false } } };
  const checked = split(absent, worker, probe + 'if ("Worker" in window) throw 2;');
  assert.equal(checked.status, 0, JSON.stringify(checked.verdict));
  assert.equal(checked.verdict.certificateStartup.candidateCertifiedNormal, true);
  for (const deployment of [first, { version: 1, profile: "window" }]) {
    const { status, verdict } = split(deployment, worker, probe);
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.ok(verdict.hostPromises.some(({ id }) => id === worker[1]));
  }
});

function compile(stringCompilation, body) {
  const features = stringCompilation ? { stringCompilation } : {};
  return split(
    { version: 1, profile: "window", features },
    ["--host-promise", "ecmascript"],
    `const marker = 7;\nconst F = Function;\n${body}`
  );
}

test("a Window that allows string compilation runs closed Function bodies against the Window", () => {
  const { status, verdict } = compile(
    "allowed",
    `const read = F("return this");
    const owner = { read };
    const first = new F("");
    if (read() !== window || owner.read() !== owner || first === new F("") || first() !== undefined) throw 1;
    export const allowsEval = typeof first === "function";`
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a Window that blocks string compilation throws a catchable error before any function exists", () => {
  const { status, verdict } = compile(
    "blocked",
    `let allowsEval = true;
    try { new F(""); } catch (_) { allowsEval = false; }
    if (allowsEval) throw 1;
    export { allowsEval };`
  );
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
});

test("string compilation stops startup when it is undeclared or outside the modeled cases", () => {
  for (const [policy, body, reason] of [
    [undefined, 'try { new F(""); } catch (_) {}', /unimplemented host constructor %Function%/],
    ["allowed", 'F("return 1");', /unimplemented host function %Function%/],
    ["blocked", "try { F({ toString() { return ''; } }); } catch (_) {}", /coerces a non-string argument/],
  ]) {
    const { status, verdict, out } = compile(policy, body);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, reason);
    assert.equal(existsSync(out), false);
  }
});
