const sections = [
  { id: "people", items: ["wave", "smile"] },
  { id: "nature", items: [] },
];
const aliases = { smile: "grin", wave: "hello" };
const pattern = /^[a-z]+$/;
const index = { sections, aliases, pattern, count: -1 };
export const startup = [sections.length, pattern.test(aliases.smile)];
export { aliases, index, pattern, sections };
