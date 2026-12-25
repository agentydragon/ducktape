import { bases } from "./bases.mjs";

class A extends bases.Cool {}
class B extends bases.Warm {}

const chosen = {
  id: 7,
  next() {
    return ++this.id;
  },
};
const other = {
  id: 3,
  next() {
    return ++this.id;
  },
};

function readOther() {
  return other.id;
}
function readChosen() {
  return chosen.id;
}
function advanceOther() {
  return other.next();
}
function advanceChosen() {
  return chosen.next();
}
export { A, B, readOther, readChosen, advanceOther, advanceChosen };
