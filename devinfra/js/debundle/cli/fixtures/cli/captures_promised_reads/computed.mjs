const custom = (value) => value;
const pick = () => Math.min;
const replaced = (Math["m" + "in"] = custom);
const least = pick();
export { least, replaced };
