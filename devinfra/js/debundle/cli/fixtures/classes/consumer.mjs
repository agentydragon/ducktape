import { Failure, ParseError, Point, Span, samples } from "./entry.mjs";
const error = new ParseError("bad token", 3);
console.log(error instanceof ParseError, error instanceof Error, error.message, error.position);
const span = Span.range(2, 7);
console.log(span instanceof Span, span.constructor === Span, span.length, Span.name, Span.range.name);
console.log(
  samples[0] instanceof Point,
  samples[0] instanceof Span,
  samples[0].describe(),
  Object.getPrototypeOf(Point) === Span
);
console.log(new Point(9).length, Point.range === Span.range, Point.range(1, 3) instanceof Point);
const failure = new Failure("lost");
console.log(failure instanceof Failure, failure instanceof Error, failure.name, failure.message);
