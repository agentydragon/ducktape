/* global host */
const custom = (value) => value;
const pick = () => Math.min;
const replaced = host(() => (Math.min = custom));
const least = pick();
export { least, replaced };
