function outer(n) {
  function inner(k) {
    return k ? inner(0) : 7;
  }
  return 1 + inner(n);
}
export { outer as read };
