const asset = new URL("/static/a.js", import.meta.url).href;
const mirror = new URL("https://cdn.example.invalid/b.js", import.meta.url).href;
async function locate(name) {
  const base = new URL("/static/", import.meta.url);
  return `${base.pathname}${name}`;
}
const sibling = new URL("./a.js", import.meta.url).href;
const limit = 3;
console.log("entry", asset, mirror, limit);
export { asset, limit, locate, mirror, sibling };
