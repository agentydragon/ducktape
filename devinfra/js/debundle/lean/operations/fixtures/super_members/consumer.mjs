import { Shape, Square, first, startup } from "./entry.mjs";
console.log(...startup);
console.log(first instanceof Square, first.size, first.scaled([2, 3]).join(","));
// Super assignment leaves the parent's prototype alone.
console.log(Object.hasOwn(first, "unit"), Shape.prototype.unit, "factor" in Shape.prototype, Shape.prototype.tag);
// Each `super` lookup starts at the home object's current prototype.
Shape.prototype.describe = function () {
  return "patched " + this.size;
};
Shape.prototype.unit = "mm";
Object.defineProperty(Shape.prototype, "label", { get: () => "relabelled" });
Shape.create = (size) => new Square(size + 1);
Shape.kind = "renamed";
const second = Square.create(1);
console.log(second.describe(), second.label, second.scaled([4]).join(","), Square.kind, second.rescale(3));
