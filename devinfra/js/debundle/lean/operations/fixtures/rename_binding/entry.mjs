const a = [1, 2, 3];
let b = 0;
function bump() {
  b += a.length;
  return b;
}
const c = {
  scale: 2,
  get total() {
    return b * this.scale;
  },
};
export { bump, c as config };
export const result = a[0] + 10;
