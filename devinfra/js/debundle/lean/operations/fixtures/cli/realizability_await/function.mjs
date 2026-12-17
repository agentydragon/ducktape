async function Worker() {
  return await Promise.resolve(42);
}
export const result = Worker();
