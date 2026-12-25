let count = 0;
function writeThenThrow(value) {
  count = value;
  throw 7;
}
function write(value) {
  count = value;
  return count;
}
const snapshot = count;
function read() {
  return count;
}
export { count, count as alias, snapshot, write, writeThenThrow, read };
