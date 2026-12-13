console.log("begin");
var retained = (n) => observer(n) + helper(n);
var observer = (n) => helper(n);
console.log("middle");
var helper = (n) => n * 2;
export { retained, observer, helper };
