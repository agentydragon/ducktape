// Keep inherited getters local to the fixture, away from Node's own objects.
export const defaults = {};
export function props(fields) {
  return { __proto__: defaults, ...fields };
}

// Reading key and deciding whether to reuse props are separate operations.
export function jsx(type, input) {
  const key = input.key ?? null;
  const values = "key" in input ? { ...input } : input;
  return { type, key, ref: values.ref ?? null, props: values };
}

export function icon({ mirror }) {
  const group = jsx("g", props({ children: [jsx("path", props()), jsx("rect", props())] }));
  return jsx("svg", props({ className: mirror ? "rtl-mirror" : "", children: group }));
}
