class Current {}
function replace() {
  Current = class {};
}
const original = read();
function read() {
  return Current;
}
export { Current, original, read, replace };
