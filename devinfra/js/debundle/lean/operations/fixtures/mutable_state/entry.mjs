let count = 0;
function increment() {
  return ++count;
}
const subtract = (amount) => (count -= amount);
const read = () => count;
export { count, increment, read, subtract };
