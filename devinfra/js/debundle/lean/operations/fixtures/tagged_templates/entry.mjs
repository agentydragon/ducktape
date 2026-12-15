export function one(tag, value) {
  return tag`a${value}\x41`;
}
export function two(tag) {
  return tag`a${0}\x41`;
}
export function invalid(tag) {
  return tag`\unicode\x${1}`;
}
export function member(foo) {
  return foo.tag`b`;
}
export const bar = 7;
