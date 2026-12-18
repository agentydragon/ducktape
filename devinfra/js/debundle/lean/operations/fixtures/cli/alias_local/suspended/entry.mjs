const seed = 32;
let alias = seed;
async function write() {
  await Promise.resolve(0);
  alias = 5;
}
async function read() {
  const delta = await Promise.resolve(2);
  return alias + delta;
}
// eslint-disable-next-line no-unused-vars -- The writer selector pins this launch by name.
const writing = write();
export const result = read();
