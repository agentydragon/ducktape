const asset = new URL("/static/a.js", import.meta.url).href;
const mirror = new URL("https://cdn.example.invalid/b.js", import.meta.url).href;
const cdn = new URL("//cdn.example.invalid/c.js", import.meta.url).href;
async function locate() {
  return new URL("/static/", import.meta.url).href;
}
const sibling = new URL("./a.js", import.meta.url).href;
const limit = 3;
function setBase(url) {
  import.meta.url = url;
}
export { asset, cdn, limit, locate, mirror, setBase, sibling };
