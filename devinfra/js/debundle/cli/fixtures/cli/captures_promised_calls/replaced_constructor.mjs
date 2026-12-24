const create = () => new Map();
const replaced = (globalThis.Map = Set);
const cache = create();
export { cache, replaced };
