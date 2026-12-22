const alias = Object;
alias.defineProperty = () => 7;
var saved = Object.defineProperty;
export const result = saved({}, "x", { value: 1 });
