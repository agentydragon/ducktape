function first() {
  return new Error().stack;
}
function second() {
  return new Error().stack;
}
function sample() {
  return new Error().stack;
}
export { first, second, sample };
