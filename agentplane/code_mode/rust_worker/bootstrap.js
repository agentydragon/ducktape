(() => {
  "use strict";
  const dispatch = globalThis.__ap_dispatch;
  const abandon = globalThis.__ap_abandon;
  const exit = globalThis.__ap_exit;
  const catalog = JSON.parse(globalThis.__ap_tools);
  const sessionId = globalThis.__ap_session_id;
  const imageDetails = JSON.parse(globalThis.__ap_image_details);
  delete globalThis.__ap_dispatch;
  delete globalThis.__ap_abandon;
  delete globalThis.__ap_exit;
  delete globalThis.__ap_tools;
  delete globalThis.__ap_session_id;
  delete globalThis.__ap_image_details;
  delete globalThis.console;

  // Fixed buffers use the capped embedder allocator; resizable and growable
  // backing stores use V8's page allocator. Remove these wrappers, including
  // the prototype constructor aliases, only when both paths share the cell's cap.
  const construct = Reflect.construct;
  for (const name of ["ArrayBuffer", "SharedArrayBuffer"]) {
    const ctor = globalThis[name];
    if (ctor === undefined) continue;
    const fixed = new Proxy(ctor, {
      construct(target, args, newTarget) {
        if (args[1]?.maxByteLength !== undefined) {
          const feature = name === "ArrayBuffer" ? "Resizable ArrayBuffers" : "Growable SharedArrayBuffers";
          throw new TypeError(feature + " are unsupported in Code Mode");
        }
        return construct(target, args.length === 0 ? [] : [args[0]], newTarget);
      },
    });
    Object.defineProperty(ctor.prototype, "constructor", { value: fixed });
    Object.defineProperty(globalThis, name, { value: fixed });
  }
  // WebAssembly memories allocate backing pages directly. Restore WebAssembly
  // only when those pages also count against the cell's cap.
  Object.defineProperty(globalThis, "WebAssembly", { value: undefined, writable: false, configurable: false });

  const encode = JSON.stringify.bind(JSON);
  const output = (op, payload) => {
    const [, acknowledged] = dispatch(encode({ op, ...payload }));
    // Output helpers are synchronous; the worker reports failed acknowledgements.
    // Drop the catch if the helpers return the acknowledgement for callers to await.
    acknowledged.catch(() => {});
  };
  const media = (op, family, value, detailOverride) => {
    const item = value !== null && typeof value === "object" ? value : {};
    let url = typeof value === "string" ? value : item[family + "_url"];
    if (!url && typeof item.mimeType === "string" && typeof item.data === "string") {
      url = "data:" + item.mimeType + ";base64," + item.data;
    }
    const comma = typeof url === "string" ? url.indexOf(",") : -1;
    const header = comma >= 0 ? url.slice(0, comma) : "";
    const data = comma >= 0 ? url.slice(comma + 1) : "";
    if (
      !header.startsWith("data:" + family + "/") ||
      !header.endsWith(";base64") ||
      header.length <= ("data:" + family + "/;base64").length ||
      /\s/.test(header) ||
      !/^[A-Za-z0-9+/]+={0,2}$/.test(data) ||
      data.length % 4 === 1 ||
      (data.includes("=") && data.length % 4 !== 0)
    ) {
      throw new TypeError(family + " output requires an inline base64 data URL");
    }
    const detail = family === "image" ? (detailOverride ?? item.detail ?? "") : "";
    if (typeof detail !== "string" || !Object.hasOwn(imageDetails, detail)) {
      throw new TypeError('Invalid image detail: expected "auto", "low", "high", "original", or "" (unspecified)');
    }
    const output_hint = op === "generated_image" ? item.output_hint : undefined;
    if (output_hint !== undefined && typeof output_hint !== "string") {
      throw new TypeError("generated image output_hint must be a string");
    }
    output(op, { data_url: url, detail: family === "image" ? imageDetails[detail] : undefined, output_hint });
  };
  const describe = (value) => (typeof value === "string" ? value : (encode(value) ?? String(value)));
  const callback = (op, args) => dispatch(encode({ op, ...args }))[1];
  const tools = Object.create(null);
  for (const definition of catalog) {
    const { name, namespace } = definition.tool_name;
    // Encoding undefined would omit arguments_json, which the worker requires.
    // Drop the default if the wire treats absent arguments as an empty object.
    tools[definition.name] = async (args = {}) =>
      callback("tool", {
        name,
        namespace,
        arguments_json: encode(args),
      });
  }
  const timers = new Set();
  const globals = {
    sessionId,
    ALL_TOOLS: catalog,
    tools,
    exit,
    text: (value) => output("text", { data: describe(value) }),
    image: (value, detail) => media("image", "image", value, detail),
    audio: (value) => media("audio", "audio", value),
    generatedImage: (value) => media("generated_image", "image", value),
    notify: async (value) => callback("notify", { text: describe(value) }),
    load: async (key) => callback("load", { key: String(key) }),
    store: async (key, value) => callback("store", { key: String(key), value_json: encode(value) }),
    yield_control: () => {
      // The worker checks this acknowledgement while yield_control is synchronous.
      // Drop the catch if callers receive and await the acknowledgement instead.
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
