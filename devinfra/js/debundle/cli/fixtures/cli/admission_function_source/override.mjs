function read() {
  return 7;
}
function describe(fn) {
  return fn.toString();
}
read.toString = function () {
  return this === read ? "override" : "wrong receiver";
};
export const text = describe(read);
