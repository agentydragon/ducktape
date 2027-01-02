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
          throw new TypeError(feature + " are unsupported in Code Mode. See /code_mode/reference.md.");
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

  const processes = (() => {
    const limits = new Map();
    const rpc = async (method, args) => {
      const call = tools[`processes__${method}`];
      if (!call) throw new Error(`processes__${method} is unavailable in this cell`);
      const result = await call({ arguments: args });
      const data = result.structuredContent;
      const error = data?.rpc_error;
      if (error || result.isError || !data) {
        throw Object.assign(new Error(`${method}: ${error?.message ?? result.content?.[0]?.text ?? "no RPC result"}`), {
          rpcResult: result,
        });
      }
      return data;
    };
    const executor = (environment_uid) => {
      if (!limits.has(environment_uid)) {
        limits.set(
          environment_uid,
          rpc("GetExecutor", { environment_uid }).catch((error) => {
            limits.delete(environment_uid);
            throw error;
          })
        );
      }
      return limits.get(environment_uid);
    };

    // Compare durations in integer nanoseconds so a fractional cap is never rounded up.
    const nanosPerSecond = 1_000_000_000n;
    const boundedWait = (config, limit, remainingMs) => {
      if (remainingMs <= 0) return "0s";
      const cap = config[limit];
      if (cap === undefined) throw new Error(`GetExecutor omitted the ${limit} limit`);
      const duration = /^(\d+)(?:\.(\d{1,9}))?s$/.exec(cap);
      if (!duration) throw new Error(`GetExecutor returned an invalid ${limit} duration: ${cap}`);
      const [, seconds, fraction = ""] = duration;
      const capNs = BigInt(seconds) * nanosPerSecond + BigInt(fraction.padEnd(9, "0"));
      if (BigInt(remainingMs) * 1_000_000n >= capNs) return cap;
      return `${Math.floor(remainingMs / 1000)}.${String(remainingMs % 1000).padStart(3, "0")}s`;
    };
    const checkDeadline = (deadline) => {
      if (!Number.isSafeInteger(deadline)) throw new TypeError("deadline must be an integer Unix time in milliseconds");
    };
    const target = ({ environment_uid, process_id }) => ({ environment_uid, process_id });
    const withPage = (handle, page, previous = {}) => {
      const next_offset = page.next_offset ?? handle.offset;
      return {
        handle: { ...target(handle), offset: next_offset },
        output: {
          ...page,
          next_offset,
          stdout: (previous.stdout ?? "") + (page.stdout ?? ""),
          stderr: (previous.stderr ?? "") + (page.stderr ?? ""),
          skipped_bytes: String(BigInt(previous.skipped_bytes ?? "0") + BigInt(page.skipped_bytes ?? "0")),
        },
      };
    };
    const drained = ({ output }) => output.closed && !output.more;
    const start = async (command, { environmentUid: environment_uid, cwd, pipeStdin, idleTimeout }, deadline) => {
      if (typeof cwd !== "string" || !cwd.startsWith("/")) throw new TypeError("cwd must be an absolute path");
      if (typeof command !== "string" && !Array.isArray(command))
        throw new TypeError("expected a shell string or argv");
      const config = await executor(environment_uid);
      const { process_id, output } = await rpc("StartProcess", {
        environment_uid,
        argv: typeof command === "string" ? [config.shell_path, "-c", command] : command,
        cwd: "file://" + cwd.split("/").map(encodeURIComponent).join("/"),
        pipe_stdin: pipeStdin,
        idle_timeout: idleTimeout ?? config.max_idle_timeout,
        wait: deadline === undefined ? undefined : boundedWait(config, "start_wait", deadline - Date.now()),
      });
      return withPage({ environment_uid, process_id, offset: "0" }, output);
    };
    const read = async (handle, wait) => {
      const { output } = await rpc("ReadProcess", { ...target(handle), offset: handle.offset, wait });
      return output;
    };
    const collect = async (result, deadline) => {
      try {
        while (!drained(result) && Date.now() < deadline) {
          const config = await executor(result.handle.environment_uid);
          const remainingMs = deadline - Date.now();
          if (remainingMs <= 0) break;
          const page = await read(result.handle, boundedWait(config, "max_wait", remainingMs));
          result = withPage(result.handle, page, result.output);
        }
        return result;
      } catch (error) {
        throw Object.assign(error, { processResult: result });
      }
    };

    return Object.freeze({
      start: (command, options) => start(command, options),
      poll: async (handle) => withPage(handle, await read(handle, "0s")),
      collect: async (handle, { deadline }) => {
        checkDeadline(deadline);
        return collect(withPage(handle, {}), deadline);
      },
      run: async (command, { deadline, ...options }) => {
        checkDeadline(deadline);
        const result = await collect(await start(command, options, deadline), deadline);
        if (!drained(result)) return result;
        try {
          await rpc("ReleaseProcess", target(result.handle));
        } catch (error) {
          throw Object.assign(error, { processResult: result });
        }
        return { ...result, handle: null };
      },
      write: (handle, text, { closeStdin } = {}) =>
        rpc("WriteProcess", { ...target(handle), text, close_stdin: closeStdin }),
    });
  })();
  const timers = new Set();
  const globals = {
    sessionId,
    ALL_TOOLS: catalog,
    tools,
    processes,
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
