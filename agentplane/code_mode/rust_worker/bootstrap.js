(() => {
  "use strict";
  const dispatch = globalThis.__ap_dispatch;
  const abandon = globalThis.__ap_abandon;
  const exit = globalThis.__ap_exit;
  const catalog = JSON.parse(globalThis.__ap_tools);
  delete globalThis.__ap_dispatch;
  delete globalThis.__ap_abandon;
  delete globalThis.__ap_exit;
  delete globalThis.__ap_tools;

  // Fixed ArrayBuffers use the capped embedder allocator. The V8 page
  // allocator used for resizable/growable backing stores has no such hook.
  const construct = Reflect.construct;
  for (const name of ["ArrayBuffer", "SharedArrayBuffer"]) {
    const ctor = globalThis[name];
    if (ctor === undefined) continue;
    const fixed = new Proxy(ctor, {
      construct(target, args, newTarget) {
        return construct(target, args.length === 0 ? [] : [args[0]], newTarget);
      },
    });
    Object.defineProperty(ctor.prototype, "constructor", { value: fixed });
    Object.defineProperty(globalThis, name, { value: fixed });
  }
  // WebAssembly memories also allocate backing pages directly.
  Object.defineProperty(globalThis, "WebAssembly", { value: undefined, writable: false, configurable: false });

  const encode = JSON.stringify.bind(JSON);
  const output = (media_type, data) => {
    const [, acknowledged] = dispatch(encode({ op: "output", media_type, data }));
    acknowledged.catch(() => {});
  };
  const describe = (value) => (typeof value === "string" ? value : (encode(value) ?? String(value)));
  const callback = (op, args) => dispatch(encode({ op, ...args }))[1];
  const tools = Object.create(null);
  for (const definition of catalog) {
    const { name, namespace } = definition.tool_name;
    tools[definition.name] = async (args = {}) =>
      callback("tool", {
        name,
        namespace,
        arguments_json: encode(args),
      });
  }
  const timers = new Set();
  const globals = {
    ALL_TOOLS: catalog,
    tools,
    exit,
    text: (value) => output("text/plain", describe(value)),
    image: (value) => output("application/vnd.agentplane.image+json", encode(value)),
    audio: (value) => output("application/vnd.agentplane.audio+json", encode(value)),
    generatedImage: (value) => output("application/vnd.agentplane.generated-image+json", encode(value)),
    notify: async (value) => callback("notify", { text: describe(value) }),
    load: async (key) => callback("load", { key: String(key) }),
    store: async (key, value) => callback("store", { key: String(key), value_json: encode(value) }),
    yield_control: () => {
      callback("yield", {}).catch(() => {});
    },
    setTimeout: (fn, millis = 0) => {
      if (typeof fn !== "function") throw new TypeError("timer callback must be a function");
      const delay = Number(millis);
      const [id, result] = dispatch(
        encode({
          op: "timer",
          millis: Number.isFinite(delay) && delay > 0 ? Math.floor(delay) : 0,
        })
      );
      timers.add(id);
      result.then(() => {
        if (timers.delete(id)) fn();
      });
      return id;
    },
    clearTimeout: (id) => {
      if (timers.delete(id)) abandon(id);
    },
  };
  for (const [name, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, name, { value, configurable: false, writable: false });
  }
})();
