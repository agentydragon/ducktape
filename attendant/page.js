// A handle to this object belongs to one main-frame document. Return it before
// asynchronous setup so the supervisor can abort even a pending installation.
({ origin, source, apiBase }) => {
  if (location.origin !== origin) throw new Error("Application origin changed");
  const lifetime = new AbortController();
  const { signal } = lifetime;
  window.addEventListener("pagehide", () => lifetime.abort(), { once: true, signal });
  let provider;
  let stream;
  let latest;

  async function setup() {
    const url = URL.createObjectURL(new Blob([source], { type: "text/javascript" }));
    try {
      const { default: install } = await import(url);
      signal.throwIfAborted();
      provider = await install({ signal });
      signal.throwIfAborted();
      stream = provider.observeSession()[Symbol.asyncIterator]();
    } finally {
      URL.revokeObjectURL(url);
    }
  }

  return {
    get active() {
      return !signal.aborted;
    },
    async next() {
      if (!stream) await setup();
      const { value, done } = await stream.next();
      signal.throwIfAborted();
      if (done) throw new Error("Observation ended");
      latest = value;
      return { state: value.state, accountId: value.accountId ?? null };
    },
    retire() {
      lifetime.abort();
      void stream?.return?.();
    },
    read(input) {
      return this.run(async (attendant, path) => {
        const response = await attendant.fetch(path, { redirect: "error", cache: "no-store" });
        return {
          status: response.status,
          content_type: response.headers.get("content-type"),
          body: new Uint8Array(await response.arrayBuffer()).toBase64(),
        };
      }, input);
    },
    async run(fn, { args, account, timeout, limit }) {
      if (signal.aborted || latest?.state !== "ready" || (latest.accountId ?? null) !== account)
        return { error: "session_changed" };
      const operation = new AbortController();
      const deadline = setTimeout(() => operation.abort(), timeout);
      const call = AbortSignal.any([signal, operation.signal]);
      const attendant = {
        signal: call,
        fetch(path, init = {}) {
          const target = new URL(path, apiBase);
          if (target.origin !== new URL(apiBase).origin) throw new Error("Unexpected API origin");
          const requestSignal = init.signal ? AbortSignal.any([init.signal, call]) : call;
          requestSignal.throwIfAborted();
          const request = new Request(target, { ...init, credentials: "include", signal: requestSignal });
          return provider.fetch ? provider.fetch(request) : window.fetch(request);
        },
      };
      try {
        const value = await fn(attendant, args);
        call.throwIfAborted();
        const json = JSON.stringify(value);
        if (json === undefined) return { error: "invalid_result" };
        if (new TextEncoder().encode(json).length > limit) return { error: "result_too_large" };
        return { json };
      } catch {
        return { error: call.aborted ? "outcome_unknown" : "javascript_error" };
      } finally {
        clearTimeout(deadline);
        operation.abort();
      }
    },
  };
};
