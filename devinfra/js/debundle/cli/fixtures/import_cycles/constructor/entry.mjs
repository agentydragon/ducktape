import { log } from "./log.mjs";
function make() {
  return new Point();
}
var Point = function () {};
const point = make();
log.push(point instanceof Point ? "true" : "false");
export { make, Point, point };
