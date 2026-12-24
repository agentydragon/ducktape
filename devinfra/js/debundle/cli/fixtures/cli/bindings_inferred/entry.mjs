const f = () => 1;
const g = function () {};
const C = class {};
const n = 7;
const r = () => [f, g, C, n];
export { f as callback, g as factory, C as Widget, r as read };
