// The worker must observe both module var cells before their declarations run.
console.log(value, saved);
saved = 7;
var saved;
var value = [saved],
  alias = value;
function bump() {
  value.push(++saved);
}
export { alias, bump, saved, value };
