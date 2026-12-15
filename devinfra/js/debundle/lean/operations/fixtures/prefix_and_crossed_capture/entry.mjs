export var trace = "begin";
var retained = (n) => observer(n) + helper(n);
var observer = (n) => helper(n);
trace += " middle";
var helper = (n) => n * 2;
export { retained, observer, helper };
