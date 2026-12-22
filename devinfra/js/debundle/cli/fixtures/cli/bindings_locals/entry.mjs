var t = "outer";
function set(value) {
  t = value;
}
function shared() {
  return t;
}
function shadow() {
  var t = "inner";
  return t;
}
function inner({ readable: t }) {
  const u = t + shared();
  return { readable: u };
}
function outer({ readable: t }) {
  const u = inner({ readable: t }).readable;
  return u + shared();
}
export { t, set, shadow, inner, outer };
