const width = 6,
  height = 7;
const area = (scale) => width * height * scale;
record("start");
const label = "area";
function describe() {
  return `${label}: ${area(1)}`;
}
var events;
function record(event) {
  events = (events || "") + event;
}
export { describe, width, events };
