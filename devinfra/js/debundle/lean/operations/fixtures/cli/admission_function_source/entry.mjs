function read() {
  return 7;
}
function describe(fn) {
  return fn.toString();
}
export const text = describe(read);
