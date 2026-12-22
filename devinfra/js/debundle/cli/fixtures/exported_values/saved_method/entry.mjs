const saved = Array.prototype.join;
function format(items, separator) {
  return items == null ? "" : saved.call(items, separator);
}
export default format;
