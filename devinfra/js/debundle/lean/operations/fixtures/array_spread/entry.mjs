const extensions = ["png", "jpeg"];
let iterations = 0;
const original = Array.prototype[Symbol.iterator];
Array.prototype[Symbol.iterator] = function () {
  if (this === extensions) iterations++;
  return original.call(this);
};
const formats = [...extensions, "avif"];
export { formats, iterations };
