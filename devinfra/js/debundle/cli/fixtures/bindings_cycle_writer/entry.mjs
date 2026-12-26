const target = 1;
let calls = 0;
function rhs() {
  calls++;
  return target;
}
function write() {
  // eslint-disable-next-line no-const-assign -- the thrown error is observable
  target = rhs();
}
function capture() {
  try {
    write();
  } catch (error) {
    return error;
  }
}
const caught = capture();
export { target, calls, caught, write };
