let state = "ready";
function capture() {
  return state;
}
function bootstrap() {
  return capture();
}
function read() {
  return bootstrap();
}
const initial = read();
export { initial, bootstrap };
