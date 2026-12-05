function a(x) {
  return x * 2;
}
class B {
  constructor(v) {
    this.v = a(v);
  }
}
const c = () => new B(3);
let d;
d = function () {
  return c().v;
};
export { a as double, B, c as make, d as read };
