export function init(read) {
  try {
    return { PI: read() };
  } catch {
    return { PI: "fallback" };
  }
}
export var Math = init(() => "primary");
export function replace(value) {
  Math.PI = value;
}
export const eager = Math.PI + "-read";
export function lazy() {
  return Math.PI;
}
