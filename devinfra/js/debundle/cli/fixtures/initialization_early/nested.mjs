function prepare() {
  const holder = { inner: {} };
  holder.inner.run = () => later ?? 0;
  return holder.inner.run();
}
const early = prepare();
var later = 42;
export { early, later };
