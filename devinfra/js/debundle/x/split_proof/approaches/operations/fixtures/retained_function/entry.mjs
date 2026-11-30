const step = 3;
var count = 0;
function collect(options) {
  for (var key in options) {
    if (options[key]) count += step;
  }
  return count;
}
export { collect, count };
