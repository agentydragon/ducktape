// esbuild's `__commonJS`, without its property-descriptor helpers.
export var Ve = (cb, mod) => () => (mod || cb((mod = { exports: {} }).exports, mod), mod.exports);
