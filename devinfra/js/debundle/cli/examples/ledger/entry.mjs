let a = 0;
function b(n) {
  a += n;
  return a;
}
function c(rate) {
  return function (units) {
    if (units < 0) throw "negative units";
    return b(rate * units);
  };
}
const d = c(3);
const e = d(2);
export { a as balance, b as credit, d as sell, e as opening };
