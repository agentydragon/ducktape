const extensions = ["png", "jpeg"];
const original = Array.prototype[Symbol.iterator];
Array.prototype[Symbol.iterator] = function () {
  if (this === extensions) console.log("iterate extensions");
  return original.call(this);
};
const formats = [...extensions, "avif"];
export { formats };
