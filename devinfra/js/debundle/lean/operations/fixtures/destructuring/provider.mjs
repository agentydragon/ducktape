const log = [];
const source = {
  get first() {
    log.push("first");
    return 1;
  },
  get pair() {
    log.push("pair");
    return [2, 3];
  },
};
const {
  pair: [second, third],
  first,
  missing = first + 10,
} = source;
log.push("provider done");
export { first, second, third, missing, log };
