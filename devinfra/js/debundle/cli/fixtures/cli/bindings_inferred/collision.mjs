const amount = () => 1;
const g = function () {};
const C = class {};
const n = 7;
const r = () => [amount, g, C, n];
export { amount as callback, g as factory, C as Widget, r as read };
