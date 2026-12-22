const registry = {};
// A bundled library body: classes using `super` inside a wrapper called with a receiver.
(function () {
  class Base {
    constructor(size) {
      this.size = size;
    }
    describe() {
      return "base " + this.size;
    }
  }
  class Derived extends Base {
    constructor(size) {
      super(size * 2);
    }
    describe() {
      return "derived(" + super.describe() + ")";
    }
  }
  this.Derived = Derived;
}).apply(typeof globalThis < "u" ? registry : {});
const label = "wrapped";
export { label, registry };
