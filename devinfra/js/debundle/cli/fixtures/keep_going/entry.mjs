const a = 7;
const b = a * 2;
let count = 0;
function bump() {
  count += 1;
  return count;
}
console.log("loaded", b);
export const result = b + bump();
export { bump };
