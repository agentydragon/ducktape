const high = "[\uD800-\uDBFF]";
const escape = "\\\\[^\uD800-\uDFFF]",
  word = "\\\\[a-z]+";
const pattern = "(" + word + "|" + escape + ")";
const label = "plain";
console.log(high.length, escape.length, pattern.length, high < "\uDC00", label);
export { escape, high, label, pattern, word };
