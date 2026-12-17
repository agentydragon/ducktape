function leaf(x) {
  return x + 1;
}
function wrap(x) {
  return leaf(x) + leaf(x);
}
function shared(x) {
  return x - 1;
}
function exposed(x) {
  return x + 2;
}
function run(x) {
  return { result: wrap(shared(exposed(x))) };
}
function other(x) {
  return shared(x);
}
export { run, other, exposed as api };
