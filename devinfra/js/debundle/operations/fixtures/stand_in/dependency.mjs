// CoreJS keeps an optional call opaque, so this module can take part in a
// split only as a stand-in.
const parts = (() => 2)?.();
export const total = 3 * parts;
export function describe(value) {
  return `total ${value}`;
}
