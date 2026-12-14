var Point = function (x) {
  this.x = x;
};
Point.prototype.shift = function (delta) {
  return new Point(this.x + delta);
};
var Span = function (start, source) {
  this.start = start;
  this.source = source;
  this.range = [start.x, 0];
};
export function point(x) {
  return new Point(x);
}
export function mark(start, source) {
  const result = {};
  if (source) result.span = new Span(start, source);
  return result;
}
