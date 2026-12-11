const describe = () => `${label}: ${count()}`;
const label = "items";
function count() {
  return 3;
}
console.log(describe());
export { describe, label, count };
