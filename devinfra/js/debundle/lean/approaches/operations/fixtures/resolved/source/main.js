const width = 6,
  height = 7;
const area = (scale) => width * height * scale;
console.log("start");
const label = "area";
function describe() {
  return `${label}: ${area(1)}`;
}
export { describe, width };
