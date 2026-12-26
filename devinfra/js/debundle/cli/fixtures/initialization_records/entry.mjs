const key = { id: "first" };
const carrier = { [key.id]: [11], last: [29] };
function makeFirst() {
  return carrier;
}
function makeSecond() {
  return carrier;
}
const receiver = key.id ? makeFirst : makeSecond;
const host = {
  consume(factory) {
    return factory();
  },
};
const first = host.consume(receiver);
const second = host.consume(receiver);
export { first, second, makeSecond };
