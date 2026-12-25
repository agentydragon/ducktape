class Base {
  constructor(options) {
    this.options = options;
  }
}
class Widget extends Base {
  constructor({ a = "default a", b, ...rest } = { b: "default b", c: "default c" }) {
    super(rest);
    this.a = a;
    this.b = b;
  }
}
export { Widget };
