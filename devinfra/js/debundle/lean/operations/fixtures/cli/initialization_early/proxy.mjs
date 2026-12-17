function prepare() {
  let observed = "not called";
  const target = new Proxy(
    {},
    {
      ownKeys() {
        observed = later;
        return [];
      },
    }
  );
  Object.freeze(target);
  return observed;
}
const early = prepare();
var later = "later";
export { early, later };
