function factory() {
  return 1;
}
const command = { run: factory };
const list = [command.run()];
function readList() {
  return list;
}
export { list, readList };
