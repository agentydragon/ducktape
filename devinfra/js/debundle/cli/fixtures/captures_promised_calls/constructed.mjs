const create = () => new Map();
const pattern = (source) => new RegExp(source, "g");
let calls = 0;
const count = () => {
  calls += 1;
  return calls;
};
const cache = create();
const words = pattern("a+");
const first = count();
export { cache, words, first, calls };
