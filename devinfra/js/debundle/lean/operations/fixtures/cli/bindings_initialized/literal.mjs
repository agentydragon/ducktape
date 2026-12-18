const initial = 1;
function write() {
  // eslint-disable-next-line no-const-assign
  initial = 3;
}
export { initial, write };
