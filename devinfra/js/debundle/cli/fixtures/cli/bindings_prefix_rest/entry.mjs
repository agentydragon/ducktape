function read() {
  return late;
}
const early = read();
var late = 3;
late = 5;
export { read, early };
