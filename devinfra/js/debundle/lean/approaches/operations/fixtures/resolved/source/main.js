const width = 6,
  height = 7;
const area = (scale) => width * height * scale;
globalThis.startups = (globalThis.startups ?? 0) + 1;
const label = "area";
function describe() {
  return `${label}: ${area(1)}`;
}
export { describe, width };
