const seed = 40;
export let twin = 40;
const alias = seed;
export function change() {
  twin = 10;
}
export var live;
export const result = (async () => {
  const delta = await Promise.resolve(2);
  change();
  live = alias + delta;
  return live;
})();
