let state = "initial";
function setState(value) {
  state = value;
}
function install() {
  return () => {
    state = "updated";
  };
}
const handle = install();
export { state, setState, handle };
