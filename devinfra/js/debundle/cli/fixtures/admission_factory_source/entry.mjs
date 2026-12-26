function make(value) {
  return function () {
    return value;
  };
}
function show(fn) {
  return fn.toString();
}
function read(item, again) {
  return (again ? read : show)(again ? item[0] : item, false);
}
const reader = make(7);
export const result = read([reader], true);
