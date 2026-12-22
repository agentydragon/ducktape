const q = () => 1;
const b = ({ a: callback = q } = {}) => callback();

function makeReader({ use: q = b } = {}) {
  return ({ payload: b }) => ({ item: { size: q({ a: b }) } });
}

export { q, b, makeReader };
