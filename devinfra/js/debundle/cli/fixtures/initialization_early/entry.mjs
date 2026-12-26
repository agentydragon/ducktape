function prepare(callback) {
  return Object.freeze({ name: "first", callback });
}
const early = prepare(() => later);
const later = "later";
export { early, later };
