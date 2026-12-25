class Shape {
  constructor(size) {
    this.size = size;
  }
  describe() {
    return "shape " + this.size;
  }
  get label() {
    return "shape";
  }
  set scale(factor) {
    this.factor = factor;
  }
  static create(size) {
    return new this(size);
  }
}
Shape.prototype.unit = "cm";
Shape.kind = "base";
class Square extends Shape {
  describe() {
    return "square(" + super.describe() + " " + super.unit + ")";
  }
  get label() {
    return super.label + "/square";
  }
  scaled(factors) {
    return factors.map((factor) => super["describe"]() + "*" + factor);
  }
  rescale(factor) {
    super.scale = factor;
    super.unit += "!";
    super["tag"] = "square";
    return this.factor + this.unit + this.tag;
  }
  static create(size) {
    return super.create(size * 2);
  }
  static get kind() {
    return super.kind + "/square";
  }
}
const first = Square.create(3);
export const startup = [first.describe(), first.label, Square.kind, first.rescale(2)];
export { Shape, Square, first };
