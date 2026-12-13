function make() {
  return new Point();
}
var Point = function () {};
const point = make();
console.log(point instanceof Point);
export { make, Point, point };
