const custom = (value) => value;
const pick = () => Math.min;
const replaced = (() => (Math.min = custom))();
const least = pick();
export { least, replaced };
