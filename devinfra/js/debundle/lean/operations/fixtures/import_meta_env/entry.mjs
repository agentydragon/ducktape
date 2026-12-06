let keyCount = 0;
function atom(init) {
  const key = `atom${++keyCount}`;
  return {
    init,
    toString() {
      return (import.meta.env ? import.meta.env.MODE : void 0) !== "production" && this.debugLabel
        ? key + ":" + this.debugLabel
        : key;
    },
  };
}
const devStore = (import.meta.env ? import.meta.env.MODE : void 0) !== "production";
const url = import.meta.url;
export { atom, devStore, url };
