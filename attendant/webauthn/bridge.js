// Chrome authenticates the extension to the per-profile native host. A live
// native port also keeps this Manifest V3 service worker awake between requests.
importScripts("page.js", "controller.js");
const proxy = chrome.webAuthenticationProxy;
const denied = { name: "NotAllowedError", message: "Local key request declined" };
let host;
let session;
let pending;
let commands = Promise.resolve();

function send(message) {
  host.postMessage({ session, ...message });
}

async function detach() {
  if (!session) return;
  session = undefined;
  pending = undefined;
  await proxy.detach();
}

async function receive(message) {
  if (message.type === "attach") {
    await detach();
    const error = await proxy.attach();
    if (error) {
      host.postMessage({ session: message.session, type: "unavailable" });
      return;
    }
    session = message.session;
    send({ type: "ready" });
  } else if (session && message.session === session) {
    if (message.type === "detach") return detach();
    if (message.type !== "reply" || pending === undefined || message.requestId !== pending) return;
    const requestId = pending;
    pending = undefined;
    await proxy.completeGetRequest(
      message.responseJson ? { requestId, responseJson: message.responseJson } : { requestId, error: denied }
    );
  }
}

// The per-extension toggle has no change event. A native port keeps this
// worker alive. Probe the capability even when all providers are disabled.
let allowed;
async function checkPermission() {
  const port = host;
  if (!port) return;
  let available = false;
  try {
    await chrome.userScripts.getScripts();
    available = true;
  } catch {
    // Chrome may expose the namespace before granting access.
  }
  if (host === port && allowed !== available) {
    allowed = available;
    port.postMessage({ type: "permission", allowed });
  }
}
setInterval(checkPermission, 2000);

function connect() {
  if (host) return;
  host = chrome.runtime.connectNative("works.allegedly.attendant");
  allowed = undefined;
  void checkPermission();
  host.onMessage.addListener((message) => {
    if (message.type === "command") return dispatch(host, message);
    commands = commands
      .then(() => receive(message))
      .catch(async () => {
        host?.postMessage({ session: message.session, type: "unavailable" });
        await detach();
      });
  });
  host.onDisconnect.addListener(() => {
    host = undefined;
    commands = commands.finally(detach);
    setTimeout(connect, 1000);
  });
}
chrome.runtime.onInstalled.addListener(connect);
chrome.runtime.onStartup.addListener(connect);

// TODO: Consider forwarding passkey registration with separate approval that identifies the site and account.
proxy.onCreateRequest.addListener(({ requestId }) => proxy.completeCreateRequest({ requestId, error: denied }));
proxy.onIsUvpaaRequest.addListener(({ requestId }) => proxy.completeIsUvpaaRequest({ requestId, isUvpaa: false }));
proxy.onRequestCanceled.addListener((requestId) => {
  if (pending === requestId) {
    pending = undefined;
    send({ type: "canceled", requestId });
  }
});
proxy.onGetRequest.addListener(({ requestId, requestDetailsJson }) => {
  const options = JSON.parse(requestDetailsJson);
  const caller = options.extensions?.remoteDesktopClientOverride;
  if (!session || pending !== undefined || !caller?.sameOriginWithAncestors) {
    return proxy.completeGetRequest({ requestId, error: denied });
  }
  pending = requestId;
  // Forward only the browser-generated origin override. No storage or PRF operations.
  options.extensions = { remoteDesktopClientOverride: caller };
  send({ type: "get", requestId, options });
});

connect();
