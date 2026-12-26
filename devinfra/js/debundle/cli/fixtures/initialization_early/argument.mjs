function prepare(value) {
  return Object.freeze({ value });
}
const early = prepare((() => later)());
var later = "later";
export { early, later };
