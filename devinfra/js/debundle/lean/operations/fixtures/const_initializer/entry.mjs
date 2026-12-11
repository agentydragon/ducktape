const box = { count: 0 };
const made = make(box);
function make(b) {
  b.count += 1;
  return { tag: "made", count: b.count };
}
function readLate() {
  try {
    return late.tag;
  } catch (e) {
    return e.name;
  }
}
const probe = readLate();
const late = make(box);
console.log(made.count, probe, late.count, box.count);
export { made, probe, late };
