// CoreJS refuses an array hole beside a spread, so this module can take part
// in a split only as an opaque stand-in.
const parts = [, ...[2]];
export const total = 3 * parts[1];
export function describe(value) {
  return `total ${value}`;
}
