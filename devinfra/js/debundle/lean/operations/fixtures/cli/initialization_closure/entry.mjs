let state = "initial";
function setState(value) {
  state = value;
}
function install() {
  return () => state;
}
const handle = install();
export { state, setState, handle };
