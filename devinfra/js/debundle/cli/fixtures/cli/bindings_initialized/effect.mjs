const initial = 1;
function write(rhs) {
  // eslint-disable-next-line no-const-assign
  initial = rhs();
}
export { initial, write };
