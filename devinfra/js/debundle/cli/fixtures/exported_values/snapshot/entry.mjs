let size = 1;
function measure(item) {
  size = item.length;
  return typeof item !== "function" && Number.isSafeInteger(size) && size >= 0;
}
export { measure };
export default size;
