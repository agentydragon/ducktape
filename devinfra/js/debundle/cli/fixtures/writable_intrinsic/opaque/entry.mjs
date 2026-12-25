const O = Object;
function replace() {
  Object.defineProperty = () => 7;
}
replace();
var saved = O.defineProperty;
export const result = saved({}, "x", { value: 1 });
