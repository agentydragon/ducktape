function a() {
  return 1;
}
function b() {
  return 2;
}
const c = b;
const d = a;
function e() {
  return d() * 10 + c();
}
export { a, b, c, d, e };
