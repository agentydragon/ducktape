const high = "[" + String.fromCharCode(0xd800) + "-" + String.fromCharCode(0xdbff) + "]";
const escape = "\\\\[^" + String.fromCharCode(0xd800) + "-" + String.fromCharCode(0xdfff) + "]",
  word = "\\\\[a-z]+";
const pattern = "(" + word + "|" + escape + ")";
const label = "plain";
export const startup = [high.length, escape.length, pattern.length, high < String.fromCharCode(0xdc00), label];
export { escape, high, label, pattern, word };
