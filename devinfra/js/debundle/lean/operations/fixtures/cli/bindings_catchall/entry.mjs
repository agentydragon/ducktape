function a() {
  return 1;
}
function b() {
  return 2;
}
export { a, a as foo, a as "x-y", b, b as "y-z" };
