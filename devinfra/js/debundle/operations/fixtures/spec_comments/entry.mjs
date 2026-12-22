const unit = 3;
const scale = (value) => value * unit;
var events = [];
record("ready");
function record(event) {
  events.push(event);
}
export { scale, events };
