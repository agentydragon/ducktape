// All commands arrive on Chrome's private native port. Pages never get an
// extension messaging endpoint. Results are untrusted data, never commands.
const managed = new Map();
let controls = Promise.resolve();

function report(entry, value) {
  if (managed.get(entry.name) === entry && host)
    host.postMessage({
      type: "state",
      name: entry.name,
      generation: entry.generation,
      document: entry.document,
      value,
    });
}

async function run(entry, documentId, code) {
  if (!allowed) throw new Error("User scripts disabled");
  const injection = {
    target: { tabId: entry.id, documentIds: [documentId] },
    world: "MAIN",
    ...code,
  };
  const [result] = code.js
    ? await chrome.userScripts.execute(injection)
    : await chrome.scripting.executeScript(injection);
  if (result?.documentId !== documentId || entry.document !== documentId || managed.get(entry.name) !== entry)
    throw new Error("Document retired");
  return result.result;
}

async function observe(entry, frame) {
  const id = frame.documentId;
  entry.document = id;
  if (new URL(frame.url).origin !== new URL(entry.url).origin) {
    report(entry, { state: "sign_in_needed" });
    return;
  }
  report(entry, { state: "starting" });
  const timer = setTimeout(() => {
    if (entry.document === id) report(entry, { state: "integration_error" });
  }, entry.timeout);
  try {
    // Only trusted native configuration supplies code. Bind CommonJS exports
    // locally so a site's module loader and global variables stay untouched.
    const code = `(() => {
      const module = {exports: {}};
      ((module, exports) => {
        ${entry.source}
      })(module, module.exports);
      (${installInPage})(module.exports.default);
    })()`;
    await run(entry, id, { js: [{ code }] });
    while (entry.document === id && managed.get(entry.name) === entry) {
      const value = await run(entry, id, { func: () => window[Symbol.for("attendant.installation")].next() });
      clearTimeout(timer);
      if (!value) throw new Error("No session observation");
      report(entry, value);
    }
  } catch {
    if (entry.document === id) report(entry, { state: "integration_error" });
  } finally {
    clearTimeout(timer);
  }
}

chrome.webNavigation.onCommitted.addListener((frame) => {
  if (frame.frameId !== 0) return;
  for (const entry of managed.values()) if (entry.id === frame.tabId) void observe(entry, frame);
});

async function countTabs() {
  const tabs = await chrome.tabs.query({});
  host?.postMessage({ type: "tabs", count: tabs.length });
}
chrome.tabs.onCreated.addListener(countTabs);
chrome.tabs.onRemoved.addListener((id) => {
  void countTabs();
  for (const entry of managed.values())
    if (entry.id === id) {
      entry.document = null;
      report(entry, { state: "starting" });
      controls = controls
        .then(async () => {
          if (managed.get(entry.name) === entry && entry.id === id) await openTab(entry);
        })
        .catch(() => report(entry, { state: "integration_error" }));
    }
});

async function blankTab() {
  // A different profile can keep Chrome alive after the owner closes this one's last window.
  const [window] = await chrome.windows.getAll({ windowTypes: ["normal"] });
  if (window) return chrome.tabs.create({ windowId: window.id, url: "about:blank", active: false });
  const created = await chrome.windows.create({ url: "about:blank", focused: false });
  return (await chrome.tabs.query({ windowId: created.id }))[0];
}

async function openTab(entry) {
  const tab = await blankTab();
  entry.id = tab.id;
  managed.set(entry.name, entry);
  await chrome.storage.session.set({ [entry.name]: entry.id });
  await chrome.tabs.update(tab.id, { url: entry.url });
}
async function configure(entry) {
  const previous = managed.get(entry.name);
  managed.delete(entry.name);
  const id = previous?.id ?? (await chrome.storage.session.get(entry.name))[entry.name];
  if (id !== undefined) await chrome.storage.session.remove(entry.name);
  // Open the replacement first. Closing the last tab would quit Chrome.
  if (entry.enabled && allowed) await openTab(entry);
  if (id === undefined) return;
  const tabs = await chrome.tabs.query({});
  const tab = tabs.find((tab) => tab.id === id);
  // During desktop use leave redirected sign-in pages alone until handback.
  if (!tab?.url || (tab.url !== "about:blank" && new URL(tab.url).origin !== new URL(entry.url).origin)) return;
  if (tabs.length === 1) await chrome.tabs.update(id, { url: "about:blank" });
  else await chrome.tabs.remove(id);
}

async function reconcile() {
  // Ownership follows tab IDs, even when an owner and a provider visit the same site.
  const tabs = await chrome.tabs.query({});
  const keep = new Set();
  for (const entry of managed.values()) {
    // onRemoved can be queued behind this command.
    if (!tabs.some((tab) => tab.id === entry.id)) await openTab(entry);
    keep.add(entry.id);
  }
  // Without the tabs permission we cannot identify arbitrary blank tabs by URL.
  // Make a known blank before closing the snapshot if no provider is running.
  if (!keep.size) await blankTab();
  for (const tab of tabs) {
    if (!keep.has(tab.id)) await chrome.tabs.remove(tab.id).catch(() => {});
  }
  await countTabs();
}

async function command(message) {
  switch (message.action) {
    case "configure":
      await configure(message);
      await countTabs();
      break;
    case "reconcile":
      await reconcile();
      break;
    case "settings":
      await chrome.windows.create({
        url: "chrome://extensions/?id=" + chrome.runtime.id,
        focused: true,
        left: 0,
        top: 0,
        width: 1260,
        height: 760,
      });
      break;
    case "window":
      await chrome.windows.create({
        url: message.provider ? chrome.runtime.getURL("login-" + message.provider + ".html") : "about:blank",
        focused: true,
      });
      break;
    case "focus": {
      const tab = await chrome.tabs.update(managed.get(message.name).id, { active: true });
      await chrome.windows.update(tab.windowId, { focused: true });
      break;
    }
    case "read": {
      const entry = managed.get(message.name);
      if (!entry || entry.generation !== message.generation || entry.document !== message.document)
        return { error: "session_changed" };
      return await run(entry, message.document, {
        func: (input) => window[Symbol.for("attendant.installation")].read(input),
        args: [message.input],
      });
    }
    default:
      throw new Error("Unknown command");
  }
  return {};
}

function dispatch(port, message) {
  // A slow fetch must not stall security-key forwarding or navigation.
  const task = message.action === "read" ? command(message) : controls.then(() => command(message));
  if (message.action !== "read") controls = task.catch(() => {});
  const reply = (result) => {
    if (host === port) port.postMessage({ type: "result", id: message.id, result });
  };
  if (message.action === "reconcile") {
    task.catch((error) => console.error("Tab cleanup failed", error));
    return;
  }
  if (message.action === "configure") {
    // Configuration is a notification. Surface failures even before there is a tab.
    task.catch(() => {
      if (host === port)
        port.postMessage({
          type: "state",
          name: message.name,
          generation: message.generation,
          value: { state: "integration_error" },
        });
    });
    return;
  }
  task.then(reply, () => reply({ error: "javascript_error" }));
}
