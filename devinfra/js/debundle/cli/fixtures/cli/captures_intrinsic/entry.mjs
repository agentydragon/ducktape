function install(run) {
  return run(Object);
}
const replacement = install((target) => (target.defineProperty = () => 7));
var saved = Object.defineProperty;
export const result = saved({}, "x", { value: 1 });
export const same = saved === replacement;
