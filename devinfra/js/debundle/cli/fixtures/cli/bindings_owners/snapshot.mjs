const snapshot = x;
try {
  var x = 10;
  var y = 20;
} catch {
  x = y = 0;
}
export { snapshot, x, y };
