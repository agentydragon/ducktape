// The test package supplies the loopback endpoint. No page scripts or host access.
importScripts("endpoint.js");

const proxy = chrome.webAuthenticationProxy;
const denied = { name: "NotAllowedError", message: "Outside the synthetic desktop session" };
let socket;
let pending;

chrome.runtime.onInstalled.addListener(() => {
  socket = new WebSocket(endpoint);
  socket.onopen = async () => {
    await proxy.attach();
    socket.send(JSON.stringify({ type: "ready" }));
  };
  socket.onclose = async () => {
    pending = undefined;
    await proxy.detach();
  };
  socket.onmessage = async ({ data }) => {
    const { requestId, responseJson } = JSON.parse(data);
    if (pending === undefined || pending !== requestId) {
      socket.send(JSON.stringify({ type: "stale", requestId }));
      return;
    }
    pending = undefined;
    await proxy.completeGetRequest({ requestId, responseJson });
  };
});
proxy.onCreateRequest.addListener(({ requestId }) => proxy.completeCreateRequest({ requestId, error: denied }));
proxy.onIsUvpaaRequest.addListener(({ requestId }) => proxy.completeIsUvpaaRequest({ requestId, isUvpaa: false }));
proxy.onRequestCanceled.addListener((requestId) => {
  if (pending === requestId) {
    pending = undefined;
    socket.send(JSON.stringify({ type: "canceled", requestId }));
  }
});
proxy.onGetRequest.addListener(({ requestId, requestDetailsJson }) => {
  const options = JSON.parse(requestDetailsJson);
  if (pending !== undefined || socket?.readyState !== WebSocket.OPEN) {
    return proxy.completeGetRequest({ requestId, error: denied });
  }
  const caller = options.extensions?.remoteDesktopClientOverride;
  if (options.rpId !== "localhost" || caller?.origin !== "http://localhost" || !caller.sameOriginWithAncestors) {
    socket.send(JSON.stringify({ type: "denied", rpId: options.rpId }));
    return proxy.completeGetRequest({ requestId, error: denied });
  }
  pending = requestId;
  socket.send(JSON.stringify({ type: "get", requestId, options }));
});
