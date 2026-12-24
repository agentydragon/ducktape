const tag = () => Symbol.for("node");
const lock = (record) => Object.seal(record);
let calls = 0;
const count = () => {
  calls += 1;
  return calls;
};
const kind = tag();
const settings = lock({ size: 1 });
const list = Array.isArray([]);
const first = count();
export { kind, settings, list, first, calls };
