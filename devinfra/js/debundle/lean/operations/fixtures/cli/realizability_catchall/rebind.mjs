var snapshot = null;
Promise.resolve().then(() => {
  snapshot = true;
});
export const initial = snapshot;
export { snapshot };
