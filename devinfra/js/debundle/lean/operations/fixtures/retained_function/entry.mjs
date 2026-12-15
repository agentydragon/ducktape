const step = 3;
var count = 0;
function collect(options) {
  const cursor = {};
  for (cursor.key in options) {
    if (options[cursor.key]) count += step;
  }
  return count;
}
export { collect, count };
