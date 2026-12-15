const initial = [value, saved];
saved = 7;
var saved;
var value = [saved],
  alias = value;
function bump() {
  value.push(++saved);
}
export { alias, bump, initial, saved, value };
