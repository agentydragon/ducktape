const initial = 1;
function write() {
  // eslint-disable-next-line no-const-assign
  initial = 3;
}
const tail = 5;
export { initial, write, tail };
