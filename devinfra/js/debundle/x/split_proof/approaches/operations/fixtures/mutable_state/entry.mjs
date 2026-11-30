let count = 0;
function increment() {
  return ++count;
}
const read = () => count;
export { count, increment, read };
