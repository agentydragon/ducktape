import { effects, promise, receiver } from "./provider.mjs";

const caught = (() => {
  try {
    receiver.check(null);
  } catch {
    return true;
  }
  return false;
})();
const resolved = Promise.resolve(promise);
export const answer = caught && resolved === promise;
export { effects };
