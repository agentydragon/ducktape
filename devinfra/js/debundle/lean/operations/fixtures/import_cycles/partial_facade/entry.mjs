function read() {
  return value;
}
try {
  read();
} catch (error) {
  console.log(error.name);
}
let value = 1;
function bump() {
  value += 1;
}
console.log("retained", read());
export { bump, read, read as readAlias };
