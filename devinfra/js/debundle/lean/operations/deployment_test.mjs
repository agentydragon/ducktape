import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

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
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "marker.mjs", units: [0] }]));
  writeFileSync(config, JSON.stringify(deployment));
  const run = spawnSync(process.env.OPERATIONS, [...flags, "--deployment", config, source, ops, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  return { status: run.status, verdict: JSON.parse(run.stdout), out };
}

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

test("declared document elements have distinct stable identities and modeled members", () => {
  const deployment = { version: 1, profile: "window", documentElementIds: ["root", "second"] };
  const source = `
    const marker = 1;
    const first = document.getElementById("root");
    const second = document.getElementById("second");
    if (first === second || first !== document.getElementById("root")) throw 1;
    if (!first || typeof first !== "object" || first.nodeType !== 1 || second.ownerDocument !== document) throw 2;
    if (!("nodeType" in second)) throw 3;
    const listener = () => { throw 4; };
    first.addEventListener("sample", listener);
    first.removeEventListener("sample", listener);
    export { marker };
  `;
  const { status, verdict } = split(deployment, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  const missing = split(deployment, [], 'const marker = 1; document.getElementById("missing"); export { marker };');
  assert.equal(missing.status, 1);
  assert.match(missing.verdict.reference.reason, /queries an undeclared element/);
  assert.equal(existsSync(missing.out), false);

  const omitted = split({ version: 1, profile: "window" }, [], source);
  assert.equal(omitted.status, 1);
  assert.match(omitted.verdict.reference.reason, /Document.prototype.getElementById/);
});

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

test("declared DOM expandos preserve absence, assignment and per-element values", () => {
  const deployment = {
    version: 1,
    profile: "window",
    documentElementIds: ["root", "second"],
    dom: {
      documentPresence: { detail: false },
      expandos: { document: ["detail", "callback"], elements: { root: ["detail"], second: ["detail"] } },
    },
  };
  const source = `
    const marker = 1;
    const first = document.getElementById("root");
    const second = document.getElementById("second");
    if ("detail" in first || "detail" in document || document.detail !== undefined || first.detail !== undefined) throw 1;
    first.detail = undefined;
    if (!("detail" in first) || "detail" in second || first.detail !== undefined) throw 2;
    const value = { count: 41 };
    second.detail = value;
    document.detail = value;
    if (second.detail !== value || document.detail !== second.detail || !("detail" in document)) throw 3;
    const callback = () => value.count + 1;
    document.callback = callback;
    if (document.callback !== callback || document.callback() !== 42) throw 4;
    export { marker };
  `;
  const { status, verdict } = split(deployment, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  for (const [statement, reason] of [
    ['document.getElementById("second").callback = 1;', /property of host value.*is written/],
    ['"callback" in document.getElementById("second");', /unsupported host in callback/],
    ["document.unobserved;", /unsupported host reference.*unobserved/],
  ]) {
    const missing = split(deployment, [], `const marker = 1; ${statement} export { marker };`);
    assert.equal(missing.status, 1, JSON.stringify(missing.verdict));
    assert.match(missing.verdict.reference.reason, reason);
    assert.equal(existsSync(missing.out), false);
  }
});

test("declared DOM expandos reject unknown elements and existing properties", () => {
  const deployment = { version: 1, profile: "window", documentElementIds: ["root"] };
  for (const [dom, reason] of [
    [{ expandos: { elements: { missing: ["detail"] } } }, /must be declared in documentElementIds/],
    [{ expandos: { document: ["getElementById"] } }, /getElementById conflicts with a known present property/],
    [{ expandos: { elements: { root: ["ownerDocument"] } } }, /ownerDocument conflicts with a known present property/],
    [{ expandos: { elements: { root: ["__proto__"] } } }, /__proto__ conflicts with a known present property/],
    [{ documentPresence: { oninput: true }, expandos: { document: ["oninput"] } }, /oninput conflicts with/],
  ]) {
    const { status, verdict, out } = split({ ...deployment, dom });
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
  }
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

test("Window startup queues microtasks without running their callbacks", () => {
  const source = `
    const marker = 1;
    const callback = () => { throw 1; };
    if (queueMicrotask(callback) !== undefined) throw 2;
    if (window.queueMicrotask(callback, "ignored") !== undefined) throw 3;
    export { marker };
  `;
  const { status, verdict } = split({ version: 1, profile: "window" }, [], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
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
  const { status, verdict } = split(first, ["--host-promise", "window-startup"]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(verdict.deployment, first);
  assert.ok(verdict.hostPromises.some(({ id }) => id === "window-startup"));
  assert.ok(verdict.hostPromises.every(({ text }) => !text.includes("Agent A")));
});

test("Window startup replays random draws and their radix-36 spellings", () => {
  const source = `
    const marker = 1;
    const first = Math.random();
    if (first !== 0.5 || first.toString(36) !== "0.i" || first.toString(36) !== "0.i") throw 1;
    const second = Math.random();
    if (second !== 0.25 || second.toString(36) !== "0.9") throw 2;
    export { marker };
  `;
  const deployment = {
    version: 1,
    profile: "window",
    random: [
      { bits: "3fe0000000000000", radix36: "0.i" },
      { bits: "3fd0000000000000", radix36: "0.9" },
    ],
  };
  const { status, verdict } = split(deployment, ["--host-promise", "ecmascript"], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.deployment, deployment);
});

test("Window startup stops when a random observation is unavailable", () => {
  const deployment = { version: 1, profile: "window", random: [{ bits: "3fe0000000000000", radix36: "0.i" }] };
  for (const [calls, reason] of [
    ["Math.random(); Math.random();", /Math.random exhausted the deployment input/],
    ["(0.25).toString(36);", /no radix-36 observation/],
  ]) {
    const { status, verdict, out } = split(
      deployment,
      ["--host-promise", "ecmascript"],
      `const marker = 1; ${calls} export { marker };`
    );
    assert.equal(status, 1);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, reason);
    assert.equal(existsSync(out), false);
  }
});

test("Window startup replays declared Date.now timestamps in call order", () => {
  const deployment = { version: 1, profile: "window", now: [8640000000000000, 12, 12] };
  const source = `
    const marker = 1;
    if (Date.now() !== 8640000000000000 || Date.now(42) !== 12 || Date.now() !== 12) throw 1;
    export { marker };
  `;
  const { status, verdict } = split(deployment, ["--host-promise", "ecmascript"], source);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.deployment, deployment);
});

test("Window startup stops when the next Date.now timestamp is unavailable", () => {
  const window = { version: 1, profile: "window" };
  for (const [deployment, calls] of [
    [window, "Date.now();"],
    [{ ...window, now: [12] }, "Date.now(); Date.now();"],
  ]) {
    const { status, verdict, out } = split(
      deployment,
      ["--host-promise", "ecmascript"],
      `const marker = 1; ${calls} export { marker };`
    );
    assert.equal(status, 1);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reference.reason, /Date.now exhausted the deployment input/);
    assert.equal(existsSync(out), false);
  }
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
    [{ ...first, documentElementIds: "root" }, /deployment\.documentElementIds/],
    [{ ...first, documentElementIds: [""] }, /deployment\.documentElementIds.*nonempty/],
    [
      { ...first, features: { openFilePicker: false, windowPresence: { showOpenFilePicker: true } } },
      /features\.windowPresence\.showOpenFilePicker/,
    ],
    [{ ...first, now: [1.5] }, /deployment\.now/],
    [{ ...first, now: [-1] }, /deployment\.now/],
    [{ ...first, now: [8640000000000001] }, /deployment\.now.*outside the supported ECMAScript date range/],
    [{ ...first, random: [{ bits: "3ff0000000000000", radix36: "0.i" }] }, /deployment\.random.*must be in/],
    [
      {
        ...first,
        random: [
          { bits: "3fe0000000000000", radix36: "0.i" },
          { bits: "3fe0000000000000", radix36: "0.j" },
        ],
      },
      /deployment\.random.*different radix-36 spellings/,
    ],
  ]) {
    const { status, verdict, out } = split(deployment);
    assert.equal(status, 1);
    assert.match(verdict.reason, field);
    assert.equal(existsSync(out), false);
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
