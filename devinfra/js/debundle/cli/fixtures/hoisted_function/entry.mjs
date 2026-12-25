const scale = 6;
// Exercise an ESM function hoist.
export const startup = mul(7);
function mul(value) {
  return value * scale;
}
export const result = mul;
