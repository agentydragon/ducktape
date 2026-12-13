console.log("before");
var observer = (n) => helper(n);
var unrelated = () => 3;
console.log("between");
var helper = (n) => n * 2;
export { observer, unrelated, helper };
