class Current {}
function replace() {
  // eslint-disable-next-line no-class-assign -- Replacing the constructor distinguishes the live export from the snapshot.
  Current = class {};
}
const original = read();
function read() {
  return Current;
}
export { Current, original, read, replace };
