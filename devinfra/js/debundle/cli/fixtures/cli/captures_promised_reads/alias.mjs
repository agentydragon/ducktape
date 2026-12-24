const custom = (value) => value;
const pick = () => Math.min;
const realm = Math;
const replaced = (realm.min = custom);
const least = pick();
export { least, replaced };
