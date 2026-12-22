let select = (callbacks) => callbacks.init;
function replace(fn) {
  select = fn;
}
function loader(callbacks) {
  let current;
  return function load() {
    if (current) return current.exports;
    current = { exports: {} };
    try {
      select(callbacks)(current.exports, current);
      return current.exports;
    } catch (error) {
      current = undefined;
      throw error;
    }
  };
}
export { loader, replace };
