// Injected with one trusted provider. Only the extension dispatches commands,
// targeting the exact tab and top-level document where it installed this object.
function installInPage(install) {
  const slot = Symbol.for("attendant.installation");
  window[slot]?.retire();
  const lifetime = new AbortController();
  const { signal } = lifetime;
  let latest;
  let stream;
  let provider;
  window.addEventListener("pagehide", () => lifetime.abort(), { once: true, signal });

  window[slot] = {
    retire() {
      lifetime.abort();
      void stream?.return?.();
    },
    async next() {
      if (!stream) {
        provider = await install({ signal });
        signal.throwIfAborted();
        stream = provider.observeSession()[Symbol.asyncIterator]();
      }
      const { value, done } = await stream.next();
      signal.throwIfAborted();
      if (done) throw new Error("Observation ended");
      latest = value;
      return { state: value.state, accountId: value.accountId ?? null, metadata: value.metadata ?? {} };
    },
    async read({ account = null, path, timeout, apiBase }) {
      if (signal.aborted || latest?.state !== "ready" || (latest.accountId ?? null) !== account)
        return { error: "session_changed" };
      const call = AbortSignal.any([signal, AbortSignal.timeout(timeout)]);
      const url = new URL(path, apiBase);
      if (url.origin !== new URL(apiBase).origin) throw new Error("Unexpected API origin");
      // Keep Fetch's same-origin default. Forcing cookies on cross-origin API
      // calls makes the browser reject wildcard CORS responses.
      const request = new Request(url, { redirect: "error", cache: "no-store", signal: call });
      const response = await (provider.fetch ? provider.fetch(request) : window.fetch(request));
      const bytes = new Uint8Array(await response.arrayBuffer());
      call.throwIfAborted();
      if (bytes.length > 3 * 1024 * 1024) return { error: "result_too_large" };
      return {
        json: JSON.stringify({
          status: response.status,
          content_type: response.headers.get("content-type"),
          body: bytes.toBase64(),
        }),
      };
    },
  };
}
