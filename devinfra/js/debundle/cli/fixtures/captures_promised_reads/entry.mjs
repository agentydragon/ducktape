const turn = () => Math.PI / 2;
const pick = () => Math.min;
let calls = 0;
const count = () => {
  calls += 1;
  return calls;
};
const angle = turn();
const least = pick();
const first = count();
export { angle, least, first, calls };
