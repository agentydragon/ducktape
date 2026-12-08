var first = function self() {
  return self;
};
var second = function self() {
  return self;
};
export const result = [
  first !== second,
  first() === first,
  second() === second,
  first.prototype.constructor === first,
  second.prototype.constructor === second,
];
