export const host = { mode: "later" };

export function register(callback) {
  host.retained = callback;
  if (host.mode === "now") host.immediate = callback();
  if (host.mode === "write") host.immediate = callback(7);
  if (host.mode === "throw") throw new Error("registration failed");
}
