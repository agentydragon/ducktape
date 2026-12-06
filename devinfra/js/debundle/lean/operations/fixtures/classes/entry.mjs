class ParseError {
  constructor(message, position) {
    this.position = undefined;
    const error = new Error(message);
    error.name = "ParseError";
    Object.setPrototypeOf(error, ParseError.prototype);
    error.position = position;
    return error;
  }
}
ParseError.prototype.__proto__ = Error.prototype;
class Span {
  constructor(start, end) {
    this.start = start;
    this.end = end;
  }
  static range(start, end) {
    return new Span(start, end);
  }
  get length() {
    return this.end - this.start;
  }
}
class Point extends Span {
  constructor(start) {
    super(start, start + 1);
    this.kind = "point";
  }
  describe() {
    return this.kind + ":" + this.length;
  }
}
class Failure extends Error {
  constructor(message) {
    super(message);
    this.name = "Failure";
  }
}
const samples = [];
samples.push(new Point(4));
console.log(samples[0].describe(), samples[0] instanceof Span);
export { Failure, ParseError, Point, Span, samples };
