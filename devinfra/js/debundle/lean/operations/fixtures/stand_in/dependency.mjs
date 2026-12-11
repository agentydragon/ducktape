// CoreJS has no BigInt literals, so this module can take part in a split only
// as an opaque stand-in.
const factor = 2n;
export const total = Number(3n * factor);
export function describe(value) {
  return `total ${value}`;
}
